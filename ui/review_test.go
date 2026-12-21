package ui

import (
	"encoding/json"
	"fmt"
	"net"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/linuxsong/ambi/agent"
	"github.com/linuxsong/ambi/internal/platform"
)

// Regression tests for issues found while reviewing the ui runtime.

// Actions are registered once per process (tests may run with -count).
var (
	reviewSubmit = NewAction("review.submit", Interact)
	reviewFlip   = NewAction("review.flip", Interact)
)

func intKeys(n int) []rowItem {
	items := make([]rowItem, n)
	for i := range items {
		items[i].id = i
	}
	return items
}

func rowKey(r rowItem) string { return fmt.Sprint(r.id) }

// Nested lists taller than the window discover new lists on every relayout
// pass. The build must still produce a frame (or an error) instead of
// returning neither, which crashed produceFrame with a nil frame.
func TestReviewNestedListsAlwaysProduceFrame(t *testing.T) {
	nested := false
	v := newView(func(cx *Cx) Element {
		if !nested {
			return Div()
		}
		return Div().Column().Child(
			List("a", Slice(intKeys(5), rowKey), func(cx *Cx, _ rowItem, _ int) Element {
				return List("b", Slice(intKeys(20), rowKey), func(cx *Cx, _ rowItem, _ int) Element {
					return List("c", Slice(intKeys(3), rowKey), func(cx *Cx, _ rowItem, _ int) Element {
						return Text("x")
					}).RowHeight(10).Height(50)
				}).RowHeight(100).Height(1000)
			}).RowHeight(1000).Height(2000).Shrink(0))
	})
	h := headless(t, v)
	var f *frame
	var err error
	h.do(func() {
		nested = true
		h.w.dirtyView(h.w.views[v])
		f, err = h.w.buildFrame()
	})
	if f == nil && err == nil {
		t.Fatal("buildFrame returned neither a frame nor an error")
	}
	h.do(func() { h.w.invalidate(v) })
	noErrors(t, h)
	if h.Find("a/4/b/12/c/2") == nil {
		t.Fatal("rows of nested lists are missing after settling")
	}
}

// When a scrolled list shrinks, the scroll offset is clamped during layout;
// the rows must be built for the clamped offset in the same frame.
func TestReviewListRowsFollowClampedScroll(t *testing.T) {
	n := 1000
	v := newView(func(cx *Cx) Element {
		return Div().Column().SizeFull().Child(
			List("list", Slice(intKeys(n), rowKey), func(cx *Cx, r rowItem, i int) Element {
				return Text(fmt.Sprint("row ", r.id)).ID("t")
			}).RowHeight(20).Grow(1))
	})
	h := headless(t, v)
	if err := h.Scroll("list", 1e9); err != nil {
		t.Fatal(err)
	}
	if h.Find("list/999/t") == nil {
		t.Fatal("last row not shown after scrolling")
	}
	h.do(func() { n = 5; h.w.invalidate(v) }) // for example a filter
	if h.Find("list/0/t") == nil {
		t.Fatal("list is empty after its items shrank")
	}
}

// Hidden (display: none) elements must not paint, take focus, hit or appear
// in semantics, but keep their element state.
func TestReviewHiddenElementsAreInert(t *testing.T) {
	hidden := true
	field := "kept"
	v := newView(func(cx *Cx) Element {
		return Div().ID("root").Column().
			Child(Button("shown", "Shown")).
			Child(Div().ID("box").Hidden(hidden).
				Child(Text("secret words")).
				Child(Button("btn", "Hidden")).
				Child(TextField("f", field).OnChange(func(_ *Cx, s string) { field = s })))
	})
	base := headless(t, newView(func(cx *Cx) Element {
		return Div().ID("root").Column().Child(Button("shown", "Shown"))
	}))
	var want int
	base.do(func() { want = len(base.w.presented.scene.Glyphs) })

	h := headless(t, v)
	var got int
	h.do(func() { got = len(h.w.presented.scene.Glyphs) })
	if got != want {
		t.Errorf("hidden subtree painted: %d glyphs, want %d", got, want)
	}
	if n := h.Find("root/box/btn"); n != nil {
		t.Errorf("hidden button in semantics: %+v", n)
	}
	h.Press("tab")
	h.Press("tab")
	if f := h.Focused(); f != "root/shown" {
		t.Errorf("tab focused %q, want root/shown only", f)
	}
	c := h.Agent()
	if _, err := c.Hello(agent.HelloParams{Capabilities: []string{agent.CapMutate}}); err != nil {
		t.Fatal(err)
	}
	obs, _ := c.Observe(agent.ObserveParams{})
	if _, err := c.Act(agent.ActParams{Rev: obs.Rev, Target: "root/box/btn", Op: agent.OpFocus}); agent.ErrorCode(err) != agent.ErrNotFound {
		t.Errorf("agent acted on a hidden element: %v", err)
	}
	// Showing the subtree again works, and its state was kept while hidden.
	h.Focus("root/box/f")
	if f := h.Focused(); f == "root/box/f" {
		t.Errorf("hidden field took focus")
	}
	h.do(func() { hidden = false; h.w.invalidate(v) })
	if err := h.Click("root/box/btn"); err != nil {
		t.Fatal(err)
	}
}

// A capture cancelled because its element became disabled must not leave
// the element pressed (showing its active style) once it is enabled again.
func TestReviewCancelledCaptureReleasesPressed(t *testing.T) {
	disabled := false
	red := RGB(0xff0000)
	v := newView(func(cx *Cx) Element {
		return Div().Child(Div().ID("b").Size(50).Background(Black).
			ActiveStyle(func(s *Style) { s.Background(red) }).
			OnClick(func(cx *Cx) {}).Disabled(disabled))
	})
	h := headless(t, v)
	p, _ := h.center("b")
	h.do(func() { h.w.pointer(pe(pMove, p)) })
	h.do(func() { h.w.pointer(pe(pDown, p)) })
	h.do(func() { disabled = true; h.w.invalidate(v) })
	h.do(func() { h.w.pointer(pe(pUp, p)) })
	h.do(func() { disabled = false; h.w.invalidate(v) })
	var bg Color
	h.do(func() {
		f := h.w.presented
		n := f.byID.get("b")
		s := n.style
		if override, ok := f.paintOverrides[n]; ok {
			s = override
		}
		bg = s.bg
	})
	if bg == red {
		t.Fatal("element still shows its active style after the press ended")
	}
}

// Accessibility actions must respect the modal scope like pointer input and
// Agents do.
func TestReviewAccessibilityRespectsModal(t *testing.T) {
	clicked := 0
	v := newView(func(cx *Cx) Element {
		return Div().ID("root").Column().
			Child(Button("behind", "Behind").OnClick(func(cx *Cx) { clicked++ })).
			Child(Overlay("dlg").Child(Button("ok", "OK")))
	})
	h := headless(t, v)
	h.do(func() { (*platformHandler)(h.w).AXAction("root/behind", "press") })
	if clicked != 0 {
		t.Fatal("accessibility press reached an element behind the modal")
	}
}

// A Render that panicked must run again at the next frame instead of the
// stale element tree being reused silently.
func TestReviewPanickingRenderIsRetried(t *testing.T) {
	label, boom := "old", false
	v := newView(func(cx *Cx) Element {
		if boom {
			boom = false
			panic("transient")
		}
		return Div().Child(Text(label).ID("t"))
	})
	h := headless(t, v)
	h.do(func() { label, boom = "new", true; h.w.invalidate(v) })
	if len(h.Errors()) == 0 {
		t.Fatal("render panic not reported")
	}
	h.do(func() { h.w.markDirty() }) // any later frame, for example a hover change
	if got := h.Find("t").Label; got != "new" {
		t.Fatalf("label = %q: the view was not rendered again", got)
	}
}

// Typed nil children are skipped like nil elements for every element type.
func TestReviewTypedNilChildren(t *testing.T) {
	v := newView(func(cx *Cx) Element {
		var menu *AnchoredElement
		var sel *SelectElement[string]
		var img *ImageElement
		var list *ListElement[int]
		return Div().Child(menu, sel, img, list, Text("ok").ID("t"))
	})
	h := headless(t, v)
	noErrors(t, h)
	if h.Find("t") == nil {
		t.Fatal("frame not presented")
	}
}

// A List without a model shows no rows instead of failing the frame.
func TestReviewListNilModel(t *testing.T) {
	v := newView(func(cx *Cx) Element {
		return Div().Child(List[int]("l", nil, func(cx *Cx, it, i int) Element { return Text("x") }))
	})
	h := headless(t, v)
	noErrors(t, h)
	if h.Find("l") == nil {
		t.Fatal("list missing")
	}
}

// Two toggles delivered before the next frame (fast clicks under load) must
// request alternating states.
func TestReviewCheckboxTogglesFasterThanFrames(t *testing.T) {
	done := false
	v := newView(func(cx *Cx) Element {
		return Div().Child(Checkbox("c", done).Text("Done").OnToggle(func(cx *Cx, v bool) { done = v }))
	})
	h := headless(t, v)
	p, _ := h.center("c")
	h.do(func() {
		for i := 0; i < 2; i++ {
			h.w.pointer(pe(pDown, p))
			h.w.pointer(pe(pUp, p))
		}
	})
	if done {
		t.Fatal("two toggles before a frame left the checkbox checked")
	}
}

// A request_id retried while the first attempt is still waiting for the
// window to settle must not run the operation again.
func TestReviewAgentInFlightRequestRunsOnce(t *testing.T) {
	clicks := 0
	v := newView(func(cx *Cx) Element {
		return Div().Child(Button("inc", "Inc").OnClick(func(cx *Cx) { clicks++ }))
	})
	h := headless(t, v)
	var outs []agent.Response
	h.do(func() {
		s := &agentSession{app: h.app, granted: Mutate, hello: true, replay: newAgentReplayCache(maxAgentReplay)}
		s.out = func(r agent.Response) { outs = append(outs, r) }
		params, _ := json.Marshal(agent.ActParams{Rev: h.w.semRev, Target: "inc", Op: agent.OpActivate, RequestID: "r1"})
		s.handle(agent.Request{ID: 1, Method: "act", Params: params})
		s.handle(agent.Request{ID: 2, Method: "act", Params: params}) // retry before the first answer
	})
	h.Settle()
	if clicks != 1 {
		t.Fatalf("operation ran %d times", clicks)
	}
	if len(outs) != 2 || outs[0].Error != nil || outs[1].Error != nil || string(outs[0].Result) != string(outs[1].Result) {
		t.Fatalf("responses = %+v", outs)
	}
	if ids := []int64{outs[0].ID, outs[1].ID}; ids[0]+ids[1] != 3 {
		t.Fatalf("response IDs = %v", ids)
	}
}

// A wait whose window closes before its condition holds fails instead of
// reporting success with an old rev.
func TestReviewAgentWaitFailsWhenWindowCloses(t *testing.T) {
	v := newView(func(cx *Cx) Element { return Div().Child(Button("b", "B")) })
	h := headless(t, v)
	c := h.Agent()
	if _, err := c.Hello(agent.HelloParams{}); err != nil {
		t.Fatal(err)
	}
	obs, err := c.Observe(agent.ObserveParams{})
	if err != nil {
		t.Fatal(err)
	}
	errc := make(chan error, 1)
	go func() {
		_, err := c.Wait(agent.WaitParams{AfterRev: obs.Rev, TimeoutMS: 5000})
		errc <- err
	}()
	for deadline := time.Now().Add(2 * time.Second); ; {
		var n int
		h.do(func() { n = len(h.w.waiters) })
		if n > 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("wait not registered")
		}
		time.Sleep(time.Millisecond)
	}
	h.do(func() { h.w.handle.Close() })
	if err := <-errc; agent.ErrorCode(err) != agent.ErrNotFound {
		t.Fatalf("wait on a closed window: %v", err)
	}
}

// Multi-line navigation keys typed before the next frame use the current
// text, not the presented frame's paragraph.
func TestReviewTextAreaKeysFasterThanFrames(t *testing.T) {
	value := ""
	v := newView(func(cx *Cx) Element {
		return Div().Child(TextArea("notes", value).OnChange(func(_ *Cx, s string) { value = s }).Width(200))
	})
	h := headless(t, v)
	h.Focus("notes")
	h.do(func() {
		h.w.textInput("abc")
		h.w.key(platform.KeyEvent{Down: true, Key: "enter"})
		h.w.textInput("abc")
		h.w.key(platform.KeyEvent{Down: true, Key: "up"})
		h.w.textInput("X")
	})
	if value != "abcX\nabc" {
		t.Fatalf("value = %q", value)
	}
}

// Typing over a selection starts a new undo step, so undo restores the
// replaced text.
func TestReviewUndoAfterSelectAll(t *testing.T) {
	value := ""
	v := newView(func(cx *Cx) Element {
		return Div().Child(TextField("f", value).OnChange(func(_ *Cx, s string) { value = s }))
	})
	h := headless(t, v)
	h.Focus("f")
	h.Type("abc")
	h.Press("mod-a")
	h.Type("x")
	h.Press("mod-z")
	if value != "abc" {
		t.Fatalf("undo after replacing the selection = %q, want %q", value, "abc")
	}
}

// Close is idempotent and methods called after it do not block forever.
func TestReviewHeadlessAfterClose(t *testing.T) {
	h := NewHeadless(newView(func(cx *Cx) Element { return Div() }), HeadlessOptions{})
	h.Close()
	done := make(chan any, 1)
	go func() {
		defer func() { done <- recover() }()
		h.Close()
		h.Settle()
		_ = h.Find("x")
	}()
	select {
	case r := <-done:
		if r != nil {
			t.Fatalf("panic after Close: %v", r)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Headless methods block after Close")
	}
}

// The scrollbar of a container lies below layers anchored inside it: clicks
// on a layer must not start a scrollbar drag of the container.
func TestReviewScrollbarDoesNotStealLayerClicks(t *testing.T) {
	options := []string{"A", "B", "C"}
	sel := 0
	v := newView(func(cx *Cx) Element {
		col := Div().ID("scroll").Column().Width(200).Height(250).OverflowYScroll().
			Child(SelectStrings("s", options).SelectedKey(options[sel]).WidthFull().OnSelect(func(cx *Cx, _ string, item string) {
				sel = slices.Index(options, item)
			}))
		for i := 0; i < 20; i++ {
			col.Child(Div().Height(40).Shrink(0))
		}
		return Div().Child(col)
	})
	h := headless(t, v)
	if err := h.Click("scroll/s"); err != nil {
		t.Fatal(err)
	}
	var opt, track Rect
	h.do(func() {
		opts := h.w.presented.byID.get("scroll/s/options")
		rows := opts.children[0].children
		opt = h.w.presented.windowBounds(rows[2])
		track, _ = h.w.presented.windowScrollbar(h.w.presented.byID.get("scroll"))
	})
	p := Point{opt.X + opt.Width - 3, opt.Y + opt.Height/2}
	if !track.Contains(p) {
		t.Fatalf("test setup: %v not in track %v", p, track)
	}
	h.ClickAt(p.X, p.Y)
	if sel != 2 {
		t.Fatalf("click on the option was taken by the scrollbar below (sel=%d)", sel)
	}
}

// A context menu placed with Position closes on a click anywhere outside
// the menu, including the element it was opened on.
func TestReviewPositionedMenuDismissedByClickInAnchor(t *testing.T) {
	var menuAt *Point
	v := newView(func(cx *Cx) Element {
		area := Div().ID("area").Size(200).Background(White).
			OnContextMenu(func(cx *Cx, x, y float32) { menuAt = &Point{x, y} })
		if menuAt != nil {
			area.Child(Anchored(Div().Column().Background(White).Child(Button("copy", "Copy"))).
				Position(menuAt.X, menuAt.Y).OnDismiss(func(cx *Cx) { menuAt = nil }))
		}
		return Div().ID("root").Child(area)
	})
	h := headless(t, v)
	p, _ := h.center("root/area")
	h.do(func() {
		h.w.pointer(platform.PointerEvent{Phase: platform.PointerDown, X: p.X, Y: p.Y, Button: platform.PointerButtonSecondary})
		h.w.pointer(platform.PointerEvent{Phase: platform.PointerUp, X: p.X, Y: p.Y, Button: platform.PointerButtonSecondary})
	})
	if h.Find("root/area/copy") == nil {
		t.Fatal("context menu not shown")
	}
	var area Rect
	h.do(func() { area = h.w.presented.byID.get("root/area").bounds })
	h.ClickAt(area.X+10, area.Y+10)
	if h.Find("root/area/copy") != nil {
		t.Fatal("click on the canvas outside the menu did not dismiss it")
	}
}

// A modal without focusable elements (a busy overlay) must not request
// frames forever, which kept the window from ever becoming idle.
func TestReviewModalWithoutFocusableSettles(t *testing.T) {
	v := newView(func(cx *Cx) Element {
		return Div().ID("root").Child(Button("b", "B")).Child(Overlay("busy").Child(Text("Please wait")))
	})
	ready := make(chan *Headless, 1)
	go func() { ready <- NewHeadless(v, HeadlessOptions{Width: 400, Height: 300}) }()
	select {
	case h := <-ready:
		defer h.Close()
		var gen1, gen2 uint64
		h.do(func() { gen1 = h.w.gen })
		h.Settle()
		h.do(func() { gen2 = h.w.gen })
		if gen2 != gen1 {
			t.Fatalf("frames keep being built while idle: gen %d -> %d", gen1, gen2)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("window never became idle")
	}
}

// Closing a dialog and focusing an element behind it in the same handler
// is a common pattern; the focus request must not be dropped because the
// presented frame still shows the dialog.
func TestReviewFocusBehindClosingModal(t *testing.T) {
	open := true
	name := ""
	v := newView(func(cx *Cx) Element {
		root := Div().ID("root").Column().Child(TextField("name", name).OnChange(func(_ *Cx, s string) { name = s }))
		if open {
			root.Child(Overlay("dlg").Child(Button("ok", "OK").OnClick(func(cx *Cx) {
				open = false
				cx.Focus("root/name")
			})))
		}
		return root
	})
	h := headless(t, v)
	if f := h.Focused(); f != "root/dlg/ok" {
		t.Fatalf("focus = %q", f)
	}
	if err := h.Click("root/dlg/ok"); err != nil {
		t.Fatal(err)
	}
	if f := h.Focused(); f != "root/name" {
		t.Fatalf("focus after closing the dialog = %q, want root/name", f)
	}
}

// Text styles set on a List apply to its rows like to any other children.
func TestReviewListRowsInheritTextStyle(t *testing.T) {
	v := newView(func(cx *Cx) Element {
		return Div().Column().Child(
			List("l", Slice(intKeys(3), rowKey), func(cx *Cx, r rowItem, i int) Element {
				return Text("row").ID("t")
			}).FontSize(20).Mono().Height(100))
	})
	h := headless(t, v)
	var ts textStyle
	h.do(func() { ts = h.w.presented.byID.get("l/0/t").ts })
	if ts.size != 20 || ts.family != monoFamilyID() {
		t.Fatalf("row text style = %+v, want size 20 monospace", ts)
	}
}

// A tooltip bubble does not take pointer input: clicks go to what is below
// it, not to the element that owns the tooltip.
func TestReviewTooltipIsTransparentToPointer(t *testing.T) {
	clicks := map[string]int{}
	v := newView(func(cx *Cx) Element {
		return Div().ID("root").Column().
			Child(Button("a", "A").Width(100).Tooltip("A tooltip that covers b").OnClick(func(cx *Cx) { clicks["a"]++ })).
			Child(Button("b", "B").Width(100).OnClick(func(cx *Cx) { clicks["b"]++ }))
	})
	h := headless(t, v)
	if err := h.Hover("root/a"); err != nil {
		t.Fatal(err)
	}
	h.do(func() { h.w.setTooltip("root/a"); h.w.markDirty() }) // as if the delay elapsed
	var b Rect
	var covered bool
	h.do(func() {
		bn := h.w.presented.byID.get("root/b")
		b = bn.bounds
		covered = !h.w.presented.contains(bn, h.w.presented.hitTest(b.Center()))
	})
	if covered {
		t.Error("the tooltip bubble is hit-tested")
	}
	h.ClickAt(b.Center().X, b.Center().Y)
	if clicks["b"] != 1 || clicks["a"] != 0 {
		t.Fatalf("clicks = %v, want b only", clicks)
	}
}

// A hidden modal (Overlay(...).Hidden(true)) does not block the window.
func TestReviewHiddenOverlayDoesNotBlock(t *testing.T) {
	clicked := 0
	v := newView(func(cx *Cx) Element {
		return Div().ID("root").Column().
			Child(Button("b", "B").OnClick(func(cx *Cx) { clicked++ })).
			Child(Overlay("dlg").Hidden(true).Child(Button("ok", "OK")))
	})
	h := headless(t, v)
	if err := h.Click("root/b"); err != nil || clicked != 1 {
		t.Fatalf("click behind a hidden overlay: %v clicked=%d", err, clicked)
	}
}

// Clicking into a text field that submits with an Action (to place the
// caret) must not submit it; Enter does.
func TestReviewClickInTextFieldDoesNotSubmit(t *testing.T) {
	submit := reviewSubmit
	value, submits := "", 0
	v := newView(func(cx *Cx) Element {
		return Div().ID("root").On(submit.Handle(func(cx *Cx) error { submits++; return nil })).
			Child(TextField("f", value).OnChange(func(_ *Cx, s string) { value = s }).Action(submit))
	})
	h := headless(t, v)
	if err := h.Click("root/f"); err != nil {
		t.Fatal(err)
	}
	h.Type("Buy milk")
	if err := h.Click("root/f"); err != nil {
		t.Fatal(err)
	}
	if submits != 0 {
		t.Fatalf("clicking into the field submitted it %d times", submits)
	}
	h.Press("enter")
	if submits != 1 {
		t.Fatalf("enter submitted %d times", submits)
	}
}

// act/invoke require the capability of the element's action; a checkbox
// driven only by an Action is not treated as an unbound click handler.
func TestReviewCheckboxActionCapability(t *testing.T) {
	flip := reviewFlip
	on := false
	v := newView(func(cx *Cx) Element {
		return Div().ID("root").On(flip.Handle(func(cx *Cx) error { on = !on; return nil })).
			Child(Checkbox("c", on).Text("Wrap").Action(flip))
	})
	h := headless(t, v)
	c := h.Agent()
	if _, err := c.Hello(agent.HelloParams{Capabilities: []string{agent.CapInteract}}); err != nil {
		t.Fatal(err)
	}
	obs, _ := c.Observe(agent.ObserveParams{})
	if _, err := c.Act(agent.ActParams{Rev: obs.Rev, Target: "root/c", Op: agent.OpToggle}); err != nil || !on {
		t.Fatalf("toggle with interact capability: %v on=%v", err, on)
	}
}

func TestHoverFollowsScrolledContent(t *testing.T) {
	v := newView(func(cx *Cx) Element {
		col := Div().ID("s").Column().Width(100).Height(60).OverflowYScroll()
		for i := 0; i < 6; i++ {
			col.Child(Div().ID(fmt.Sprint("r", i)).Height(30).Shrink(0).
				HoverStyle(func(s *Style) { s.Background(Black) }))
		}
		return Div().Child(col)
	})
	h := headless(t, v)
	if err := h.Hover("s/r0"); err != nil {
		t.Fatal(err)
	}
	if err := h.Scroll("s", 30); err != nil {
		t.Fatal(err)
	}
	var r0, r1 bool
	h.do(func() {
		r0 = h.w.states["s/r0"] != nil && h.w.states["s/r0"].hovered
		r1 = h.w.states["s/r1"] != nil && h.w.states["s/r1"].hovered
	})
	if r0 || !r1 {
		t.Fatalf("hover after scroll: r0=%v r1=%v", r0, r1)
	}
}

func TestAgentReplyDuringAnimation(t *testing.T) {
	n := 0
	v := newView(func(cx *Cx) Element {
		cx.RequestAnimationFrame() // a never-ending animation
		return Div().Child(Button("b", fmt.Sprint(n)).OnClick(func(cx *Cx) { n++ }))
	})
	h := NewHeadless(v, HeadlessOptions{Width: 200, Height: 100, ManualClock: true})
	defer h.Close()
	c := h.Agent()
	c.Hello(agent.HelloParams{Capabilities: []string{agent.CapMutate}})
	obs, err := c.Observe(agent.ObserveParams{})
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	res, err := c.Act(agent.ActParams{Rev: obs.Rev, Target: "b", Op: agent.OpActivate})
	if err != nil {
		t.Fatal(err)
	}
	if d := time.Since(start); d > 2*time.Second || res.Rev == obs.Rev {
		t.Fatalf("act took %v, rev %d -> %d", d, obs.Rev, res.Rev)
	}
	// A rejected request_id may be retried successfully later.
	if _, err := c.Act(agent.ActParams{Rev: 0, Target: "b", Op: agent.OpActivate, RequestID: "x"}); agent.ErrorCode(err) != agent.ErrStale {
		t.Fatalf("expected stale, got %v", err)
	}
	obs, _ = c.Observe(agent.ObserveParams{})
	if _, err := c.Act(agent.ActParams{Rev: obs.Rev, Target: "b", Op: agent.OpActivate, RequestID: "x"}); err != nil {
		t.Fatalf("retry after stale: %v", err)
	}
}

func TestSelectKeyboard(t *testing.T) {
	opts := []string{"a", "b", "c"}
	sel := 0
	v := newView(func(cx *Cx) Element {
		return Div().Child(SelectStrings("s", opts).SelectedKey(opts[sel]).OnSelect(func(cx *Cx, _ string, item string) {
			sel = slices.Index(opts, item)
		}))
	})
	h := headless(t, v)
	h.Focus("s")
	h.Press("down") // opens popup and highlights "b" without committing
	if sel != 0 || h.Find("s").Expanded == nil || !*h.Find("s").Expanded {
		t.Fatalf("first down: sel=%d expanded=%v", sel, h.Find("s").Expanded)
	}
	h.Press("down") // highlights "c"
	h.Press("down") // stays at the last option
	if sel != 0 {
		t.Fatalf("navigation must not commit while open: sel=%d", sel)
	}
	h.Press("enter")
	if sel != 2 {
		t.Fatalf("enter sel = %d, want 2", sel)
	}
	h.Press("up") // opens popup and highlights "b"
	h.Press("enter")
	if sel != 1 || h.Find("s").Value != "b" {
		t.Fatalf("sel = %d value %q", sel, h.Find("s").Value)
	}
}

func TestClickingBlankModalSpaceHidesFocusRing(t *testing.T) {
	v := newView(func(cx *Cx) Element {
		return Div().ID("root").Child(Overlay("dlg").Child(
			Div().ID("card").Column().Padding(40).Background(White).Child(Button("ok", "OK"))))
	})
	h := headless(t, v)
	var ring bool
	h.do(func() { ring = h.w.focusVisible })
	if h.Focused() != "root/dlg/card/ok" || !ring {
		t.Fatalf("autofocus %q ring %v", h.Focused(), ring)
	}
	b := h.Find("root/dlg/card").Bounds
	h.ClickAt(b[0]+5, b[1]+5) // padding area of the card
	h.do(func() { ring = h.w.focusVisible })
	if h.Focused() != "root/dlg/card/ok" || ring {
		t.Fatalf("after blank click: focus %q ring %v", h.Focused(), ring)
	}
}

func TestCancelledDragGetsEnd(t *testing.T) {
	var phases []DragPhase
	show := true
	v := newView(func(cx *Cx) Element {
		d := Div().ID("root").Size(200)
		if show {
			d.Child(Div().ID("h").Size(50).Background(Black).OnDrag(func(cx *Cx, e DragEvent) {
				phases = append(phases, e.Phase)
				if e.Phase == DragMove {
					show = false // the handle disappears mid-drag
				}
			}))
		}
		return d
	})
	h := headless(t, v)
	p, _ := h.center("root/h")
	h.do(func() { h.w.pointer(pe(pDown, p)) })
	h.do(func() { h.w.pointer(pe(pMove, Point{p.X + 5, p.Y})) })
	if len(phases) != 3 || phases[2] != DragEnd {
		t.Fatalf("phases = %v", phases)
	}
}

func TestAgentUnixSocket(t *testing.T) {
	path := filepath.Join(t.TempDir(), "a.sock")
	n := 0
	v := newView(func(cx *Cx) Element {
		return Div().Child(Button("b", fmt.Sprint("n=", n)).OnClick(func(cx *Cx) { n++ }))
	})
	h := headless(t, v)
	var err error
	h.Run(func(app *App) { err = app.startAgent("unix:" + path) })
	if !ownerOnlySockets {
		if err == nil {
			t.Fatal("unix socket accepted without owner-only permissions")
		}
		return
	}
	if err != nil {
		skipIfSandboxSocketBlocked(t, err)
		t.Fatal(err)
	}
	t.Cleanup(func() { h.app.agentListener.Close() })
	checkAgentSocketPermissions(t, path)
	conn, err := net.Dial("unix", path)
	if err != nil {
		skipIfSandboxSocketBlocked(t, err)
		t.Fatal(err)
	}
	defer conn.Close()
	c := agent.NewClient(conn, conn)
	if _, err := c.Hello(agent.HelloParams{Capabilities: []string{agent.CapMutate}}); err != nil {
		t.Fatal(err)
	}
	obs, _ := c.Observe(agent.ObserveParams{})
	if _, err := c.Act(agent.ActParams{Rev: obs.Rev, Target: "b", Op: agent.OpActivate}); err != nil || n != 1 {
		t.Fatalf("act over socket: %v n=%d", err, n)
	}
	if err := h.app.startAgent("tcp:1"); err == nil {
		t.Fatal("bad spec accepted")
	}
}

func TestObserveSubtree(t *testing.T) {
	v := newView(func(cx *Cx) Element {
		return Div().ID("root").Child(Div().ID("a").Child(Div().ID("b").Child(Button("c", "C").OnClick(func(*Cx) {}))))
	})
	h := headless(t, v)
	c := h.Agent()
	if _, err := c.Hello(agent.HelloParams{}); err != nil {
		t.Fatal(err)
	}
	obs, err := c.Observe(agent.ObserveParams{Root: "root/a", MaxDepth: 1})
	if err != nil {
		t.Fatal(err)
	}
	if obs.Tree.ID != "root/a" || len(obs.Tree.Children) != 1 || obs.Tree.Children[0].Children != nil {
		t.Fatalf("subtree %+v", obs.Tree)
	}
	if _, err := c.Observe(agent.ObserveParams{Root: "nope"}); agent.ErrorCode(err) != agent.ErrNotFound {
		t.Fatalf("missing root: %v", err)
	}
}

func TestSelectableText(t *testing.T) {
	v := newView(func(cx *Cx) Element {
		return Div().Padding(10).Child(Text("hello selectable world").ID("t").Selectable().Width(400))
	})
	h := headless(t, v)
	b := h.Find("t").Bounds
	y := b[1] + 6 // on the first line (the text box is stretched taller)
	h.Drag(b[0]+1, y, b[0]+b[2]-1, y)
	h.Press("mod-c")
	if got := h.Clipboard(); got != "hello selectable world" {
		t.Fatalf("drag-select copy = %q", got)
	}
	h.ClickAt(b[0]+1, y)
	h.Press("mod-c") // empty selection: clipboard unchanged
	h.Press("mod-a")
	h.Press("mod-c")
	if got := h.Clipboard(); got != "hello selectable world" {
		t.Fatalf("select-all copy = %q", got)
	}
}

func TestMissingIDErrorsSayWhere(t *testing.T) {
	v := newView(func(cx *Cx) Element {
		return Div().ID("panel").Child(Div().Role(RoleButton).Label("Save").OnClick(func(*Cx) {}))
	})
	h := headless(t, v)
	errs := h.Errors()
	if len(errs) == 0 || !strings.Contains(errs[0].Error(), `button "Save" under "panel" needs an ID`) {
		t.Fatalf("errors = %v", errs)
	}
}

func TestHeadlessRunGoexitDoesNotDeadlock(t *testing.T) {
	h := NewHeadless(newView(func(*Cx) Element { return Div() }), HeadlessOptions{})
	t.Cleanup(h.Close)

	returned := make(chan struct{})
	go func() {
		defer close(returned)
		h.Run(func(*App) {
			runtime.Goexit()
		})
	}()

	select {
	case <-returned:
	case <-time.After(2 * time.Second):
		t.Fatal("Headless.Run deadlocked after callback called runtime.Goexit")
	}
}

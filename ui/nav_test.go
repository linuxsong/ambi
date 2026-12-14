package ui

import (
	"encoding/json"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/linuxsong/ambi/agent"
	"github.com/linuxsong/ambi/internal/scene"
)

type tabsView struct {
	keys   []string
	sel    string
	closed []string
	width  float32
}

func (v *tabsView) Render(cx *Cx) Element {
	tabs := Tabs("tabs", v.sel).Label("Queries").
		OnSelect(func(cx *Cx, key string) { v.sel = key }).
		OnClose(func(cx *Cx, key string) {
			v.closed = append(v.closed, key)
			v.keys = slices.DeleteFunc(v.keys, func(k string) bool { return k == key })
		})
	for _, k := range v.keys {
		tabs.Tab(k, "Query "+k)
	}
	return Div().ID("root").Column().Child(tabs.Width(v.width)).Child(Text("panel " + v.sel).ID("panel"))
}

func agentHello(t *testing.T, h *Headless, cap string) (*agent.Client, uint64) {
	t.Helper()
	c := h.Agent()
	if _, err := c.Hello(agent.HelloParams{Client: "t", Capabilities: []string{cap}}); err != nil {
		t.Fatal(err)
	}
	obs, err := c.Observe(agent.ObserveParams{})
	if err != nil {
		t.Fatal(err)
	}
	return c, obs.Rev
}

func TestTabsMouseKeysAgent(t *testing.T) {
	v := &tabsView{keys: []string{"a", "b", "c", "d"}, sel: "a", width: 600}
	h := headless(t, v)
	n := h.Find("root/tabs")
	if n.Role != "tablist" || n.Label != "Queries" || len(n.Children) != 4 {
		t.Fatalf("tablist %+v", n)
	}
	tab := h.Find("root/tabs/a")
	if tab.Role != "tab" || tab.Label != "Query a" || !tab.Selected || len(tab.Children) != 1 {
		t.Fatalf("tab %+v", tab)
	}
	if c := tab.Children[0]; c.ID != "root/tabs/a/close" || c.Role != "button" || c.Label != "Close Query a" {
		t.Fatalf("close button %+v", c)
	}

	if err := h.Click("root/tabs/c"); err != nil || v.sel != "c" || !h.Find("root/tabs/c").Selected || h.Find("root/tabs/a").Selected {
		t.Fatalf("click: %v sel %q", err, v.sel)
	}
	if h.Focused() != "root/tabs" {
		t.Fatalf("focus %q", h.Focused())
	}
	for _, step := range []struct{ key, want string }{
		{"right", "d"}, {"right", "a"}, {"left", "d"}, {"home", "a"}, {"end", "d"},
	} {
		h.Press(step.key)
		if v.sel != step.want {
			t.Fatalf("%s: sel %q want %q", step.key, v.sel, step.want)
		}
	}

	if err := h.Click("root/tabs/b/close"); err != nil || !slices.Equal(v.closed, []string{"b"}) || v.sel != "d" {
		t.Fatalf("close click: %v closed %v sel %q", err, v.closed, v.sel)
	}
	if err := h.MiddleClick("root/tabs/c"); err != nil || !slices.Equal(v.closed, []string{"b", "c"}) {
		t.Fatalf("middle click: %v closed %v", err, v.closed)
	}
	if h.Find("root/tabs/c") != nil || len(h.Find("root/tabs").Children) != 2 {
		t.Fatal("closed tabs still shown")
	}

	// Selecting is Interact; closing (it may discard data) needs Mutate.
	c, rev := agentHello(t, h, agent.CapInteract)
	if _, err := c.Act(agent.ActParams{Rev: rev, Target: "root/tabs/a", Op: agent.OpActivate}); err != nil || v.sel != "a" {
		t.Fatalf("agent select: %v sel %q", err, v.sel)
	}
	obs, _ := c.Observe(agent.ObserveParams{})
	if _, err := c.Act(agent.ActParams{Rev: obs.Rev, Target: "root/tabs/a/close", Op: agent.OpActivate}); agent.ErrorCode(err) != agent.ErrDenied {
		t.Fatalf("agent close with interact: %v", err)
	}
	noErrors(t, h)
}

func TestTabsOverflowScrollsSelectedIntoView(t *testing.T) {
	v := &tabsView{sel: "t0", width: 300}
	for i := 0; i < 20; i++ {
		v.keys = append(v.keys, fmt.Sprint("t", i))
	}
	h := headless(t, v)
	scrollX := func() float32 {
		var x float32
		h.do(func() { x = h.w.presented.byID.get("root/tabs").scroll.X })
		return x
	}
	if scrollX() != 0 {
		t.Fatalf("initial scroll %v", scrollX())
	}
	h.Focus("root/tabs")
	h.Press("end")
	if v.sel != "t19" || scrollX() <= 0 {
		t.Fatalf("end: sel %q scroll %v", v.sel, scrollX())
	}
	// The selected tab is fully inside the bar.
	bar, tab := h.Find("root/tabs").Bounds, h.Find("root/tabs/t19").Bounds
	if tab[0] < bar[0] || tab[0]+tab[2] > bar[0]+bar[2]+0.5 {
		t.Fatalf("selected tab %v outside bar %v", tab, bar)
	}
	h.Press("home")
	if scrollX() != 0 {
		t.Fatalf("home: scroll %v", scrollX())
	}
	// A vertical wheel scrolls the horizontal tab bar.
	if err := h.Scroll("root/tabs", 50); err != nil || scrollX() != 50 {
		t.Fatalf("wheel: %v scroll %v", err, scrollX())
	}
	noErrors(t, h)
}

type splitView struct {
	pos      float32
	vertical bool
	resizes  int
}

func (v *splitView) Render(cx *Cx) Element {
	s := Split("split",
		Pane("sidebar", Div().ID("left").Background(Black)).Size(v.pos).MinSize(100).Label("Sidebar").
			OnResize(func(cx *Cx, p float32) { v.pos = p; v.resizes++ }),
		Pane("content", Div().ID("right")).MinSize(150),
	)
	if v.vertical {
		s.Vertical()
	}
	return Div().ID("root").Column().Child(s.Grow(1))
}

func TestSplitDragKeysAgent(t *testing.T) {
	v := &splitView{pos: 200}
	h := headless(t, v) // 400x300
	div := h.Find("root/split/sidebar-divider")
	if div.Role != "separator" || div.Value != "200" || div.Label != "Resize Sidebar" {
		t.Fatalf("divider %+v", div)
	}
	// Panes are filled by their content.
	if l := h.Find("root/split/sidebar/left").Bounds; l != [4]float32{0, 0, 200, 300} {
		t.Fatalf("left pane %v", l)
	}
	if r := h.Find("root/split/content/right").Bounds; r != [4]float32{206, 0, 194, 300} {
		t.Fatalf("right pane %v", r)
	}
	p := Point{div.Bounds[0] + 3, 150}
	h.Drag(p.X, p.Y, p.X-30, p.Y)
	if v.pos != 170 || h.Find("root/split/sidebar/left").Bounds[2] != 170 {
		t.Fatalf("drag: pos %v", v.pos)
	}
	// Both minimums hold: 100 for the first pane, 150 for the second.
	h.Drag(p.X-30, p.Y, 0, p.Y)
	if v.pos != 100 {
		t.Fatalf("drag past min: %v", v.pos)
	}
	h.Drag(103, p.Y, 400, p.Y)
	if v.pos != 400-6-150 {
		t.Fatalf("drag past max: %v", v.pos)
	}
	h.Focus("root/split/sidebar-divider")
	h.Press("left")
	h.Press("left")
	if v.pos != 224 {
		t.Fatalf("keys: %v", v.pos)
	}
	h.Press("home")
	if v.pos != 100 {
		t.Fatalf("home: %v", v.pos)
	}
	h.Press("end")
	if v.pos != 244 {
		t.Fatalf("end: %v", v.pos)
	}
	c, rev := agentHello(t, h, agent.CapMutate)
	val, _ := json.Marshal("180")
	if _, err := c.Act(agent.ActParams{Rev: rev, Target: "root/split/sidebar-divider", Op: agent.OpSetValue, Value: val}); err != nil {
		t.Fatal(err)
	}
	if v.pos != 180 || h.Find("root/split/sidebar-divider").Value != "180" {
		t.Fatalf("agent: %v", v.pos)
	}
	// A narrow window: the first pane gives way to the second's minimum.
	h.Resize(300, 300, 1)
	if l, r := h.Find("root/split/sidebar/left").Bounds[2], h.Find("root/split/content/right").Bounds[2]; l != 300-6-150 || r != 150 {
		t.Fatalf("narrow: left %v right %v", l, r)
	}
	h.Resize(400, 300, 1)
	if l := h.Find("root/split/sidebar/left").Bounds[2]; l != 180 {
		t.Fatalf("wide again: left %v", l)
	}
	noErrors(t, h)
}

func TestSplitVertical(t *testing.T) {
	v := &splitView{pos: 120, vertical: true}
	h := headless(t, v)
	if l := h.Find("root/split/sidebar/left").Bounds; l != [4]float32{0, 0, 400, 120} {
		t.Fatalf("top pane %v", l)
	}
	div := h.Find("root/split/sidebar-divider").Bounds
	x, y := div[0]+div[2]/2, div[1]+3
	h.Drag(x, y, x, y+20)
	if v.pos != 140 {
		t.Fatalf("drag: %v", v.pos)
	}
	h.Focus("root/split/sidebar-divider")
	h.Press("down") // stops at 300-6-150
	h.Press("left") // not this split's axis
	if v.pos != 144 {
		t.Fatalf("down: %v", v.pos)
	}
	h.Press("up")
	if v.pos != 134 {
		t.Fatalf("up: %v", v.pos)
	}
	noErrors(t, h)
}

type progressView struct {
	value   float32
	show    bool
	hide    bool
	spinner bool
}

func (v *progressView) Render(cx *Cx) Element {
	root := Div().ID("root").Column().Gap(8).Padding(8).
		Child(ProgressBar(v.value).ID("bar").Label("Download"))
	if v.show {
		var busy Element = ProgressBar(0).Indeterminate().ID("busy")
		if v.spinner {
			busy = Spinner().ID("busy").Size(20).Label("Loading")
		}
		root.Child(Div().ID("box").Hidden(v.hide).Child(busy))
	}
	return root
}

func TestProgressSemantics(t *testing.T) {
	v := &progressView{value: 0.25}
	h := headless(t, v)
	n := h.Find("root/bar")
	if n.Role != "progressbar" || n.Value != "0.25" || n.Label != "Download" {
		t.Fatalf("bar %+v", n)
	}
	h.do(func() { v.value = 7; h.w.invalidate(v) })
	if got := h.Find("root/bar").Value; got != "1" {
		t.Fatalf("clamped value %q", got)
	}
	h.do(func() { v.show, v.spinner = true, true; h.w.invalidate(v) })
	if n := h.Find("root/box/busy"); n.Role != "progressbar" || n.Label != "Loading" || n.Value != "" {
		t.Fatalf("spinner %+v", n)
	}
	if b := h.Find("root/box/busy").Bounds; b[2] != 20 || b[3] != 20 {
		t.Fatalf("spinner size %v", b)
	}
	// Without a manual clock nothing drives frames: indicators stand still.
	if h.Animating() {
		t.Fatal("headless without clock animates")
	}
	noErrors(t, h)
}

func TestIndicatorsAnimateOnlyWhileVisible(t *testing.T) {
	for _, spinner := range []bool{false, true} {
		v := &progressView{value: 0.5, spinner: spinner}
		h := NewHeadless(v, HeadlessOptions{Width: 300, Height: 200, ManualClock: true})
		set := func(fn func()) { h.do(func() { fn(); h.w.invalidate(v) }) }
		if h.Animating() {
			t.Fatal("determinate bar animates")
		}
		set(func() { v.show = true })
		if !h.Animating() {
			t.Fatalf("spinner=%v: indicator does not animate", spinner)
		}
		rev, renders := h.Rev(), h.Renders()
		var gen uint64
		h.do(func() { gen = h.w.presented.gen })
		h.Advance(100 * time.Millisecond)
		var gen2 uint64
		h.do(func() { gen2 = h.w.presented.gen })
		if gen2 == gen || h.Rev() != rev || h.Renders() != renders {
			t.Fatalf("animation frame: gen %d->%d rev %d->%d renders %d->%d", gen, gen2, rev, h.Rev(), renders, h.Renders())
		}
		set(func() { v.hide = true })
		if h.Animating() {
			t.Fatalf("spinner=%v: hidden indicator animates", spinner)
		}
		set(func() { v.hide = false })
		if !h.Animating() {
			t.Fatal("shown again: not animating")
		}
		set(func() { v.show = false })
		if h.Animating() {
			t.Fatalf("spinner=%v: removed indicator animates", spinner)
		}
		h.Close()
	}
}

func TestIndicatorScrolledOutOfViewStops(t *testing.T) {
	v := newView(func(cx *Cx) Element {
		return Div().ID("scroll").Column().Height(100).OverflowYScroll().
			Child(Div().Height(300).Shrink(0)).
			Child(Spinner().ID("spin"))
	})
	h := NewHeadless(v, HeadlessOptions{Width: 200, Height: 100, ManualClock: true})
	defer h.Close()
	if h.Animating() {
		t.Fatal("spinner below the fold animates")
	}
	h.Scroll("scroll", 400)
	if !h.Animating() {
		t.Fatal("visible spinner does not animate")
	}
}

type toastView struct {
	name    string
	modal   bool
	actions int
	last    string
}

func (v *toastView) Render(cx *Cx) Element {
	root := Div().ID("root").Column().Gap(8).Padding(8).
		Child(TextField("name", v.name).OnChange(func(_ *Cx, s string) { v.name = s })).
		Child(Button("save", "Save").OnClick(func(cx *Cx) {
			v.last = cx.Toast(Toast{Text: "Saved", Action: "Undo", OnAction: func(cx *Cx) { v.actions++ }})
		})).
		Child(Button("fail", "Fail").OnClick(func(cx *Cx) {
			v.last = cx.Toast(Toast{Text: "Query failed", Kind: ToastError, Duration: -1})
		}))
	if v.modal {
		root.Child(Overlay("dlg").Child(Div().Padding(20).Background(White).Child(Button("ok", "OK").OnClick(func(cx *Cx) { v.modal = false }))))
	}
	return root
}

// DismissToast removes the toast it names, whichever it is, and keeps the
// others.
func TestDismissToastKeepsOthers(t *testing.T) {
	v := &toastView{}
	h := NewHeadless(v, HeadlessOptions{Width: 500, Height: 400, ManualClock: true})
	defer h.Close()
	h.Click("root/fail")
	first := v.last
	h.Click("root/fail")
	h.Click("root/fail")
	h.do(func() { (&Cx{w: h.w, view: v}).DismissToast(first) })
	if h.Find("toasts/t1") != nil || h.Find("toasts/t2") == nil || h.Find("toasts/t3") == nil {
		t.Fatalf("after dismissing %s: %v", first, h.Errors())
	}
}

func TestToastTimingHoverAndAction(t *testing.T) {
	v := &toastView{}
	h := NewHeadless(v, HeadlessOptions{Width: 500, Height: 400, ManualClock: true})
	defer h.Close()
	h.Click("root/save")
	n := h.Find("toasts/t1")
	if n == nil || n.Role != "status" || n.Label != "Saved" || v.last != "toasts/t1" {
		t.Fatalf("toast %+v (%q)", n, v.last)
	}
	if len(n.Children) != 2 || n.Children[0].Label != "Undo" || n.Children[1].Label != "Dismiss" {
		t.Fatalf("toast children %+v", n.Children)
	}
	// Bottom-right corner.
	if b := n.Bounds; b[0]+b[2] != 500-toastMargin || b[1]+b[3] != 400-toastMargin {
		t.Fatalf("toast bounds %v", b)
	}
	h.Advance(200 * time.Millisecond) // the button's hover transition
	if h.Animating() {
		t.Fatal("a toast requests frames")
	}
	h.Advance(4700 * time.Millisecond)
	if h.Find("toasts/t1") == nil {
		t.Fatal("toast gone early")
	}
	h.Advance(200 * time.Millisecond)
	if h.Find("toasts/t1") != nil {
		t.Fatal("toast did not hide")
	}

	// The pointer resting on a toast keeps it.
	h.Click("root/save")
	h.Hover("toasts/t2")
	h.Advance(6 * time.Second)
	if h.Find("toasts/t2") == nil {
		t.Fatal("hovered toast hid")
	}
	h.do(func() { h.w.pointer(pe(pMove, Point{10, 10})) })
	h.Advance(time.Second)
	if h.Find("toasts/t2") != nil {
		t.Fatal("toast stays after the pointer left")
	}

	h.Click("root/save")
	if err := h.Click("toasts/t3/action"); err != nil || v.actions != 1 || h.Find("toasts/t3") != nil {
		t.Fatalf("action: %v actions %d", err, v.actions)
	}
	noErrors(t, h)
}

func TestToastActionRequiresLiveEntry(t *testing.T) {
	var id, replacement string
	actions := 0
	h := headless(t, newView(func(*Cx) Element {
		return Button("show", "Show").OnClick(func(cx *Cx) {
			id = cx.Toast(Toast{Text: "Saved", Duration: -1, Action: "Undo", OnAction: func(cx *Cx) {
				actions++
				replacement = cx.Toast(Toast{Text: "Undone", Duration: -1})
			}})
		})
	}))
	for _, first := range []string{"close", "action"} {
		must(t, h.Click("show"))
		// Press twice against the same presented frame, as Agent/AX can.
		h.do(func() {
			frame := h.w.presented
			for _, button := range []string{first, "action"} {
				if err := h.w.press(frame.byID.get(id + "/" + button)); err != nil {
					t.Error(err)
				}
			}
		})
		if h.Find(id) != nil || first == "close" && actions != 0 {
			t.Fatalf("%s then action: toast=%v actions=%d", first, h.Find(id), actions)
		}
	}
	if actions != 1 || h.Find(replacement) == nil {
		t.Fatalf("actions=%d replacement=%q", actions, replacement)
	}
	noErrors(t, h)
}

func TestToastFocusModalAgent(t *testing.T) {
	v := &toastView{}
	h := NewHeadless(v, HeadlessOptions{Width: 500, Height: 400, ManualClock: true})
	defer h.Close()
	h.Click("root/name")
	h.Click("root/fail")
	h.Focus("root/name")
	n := h.Find("toasts/t1")
	if n == nil || n.Role != "alert" || n.Label != "Query failed" {
		t.Fatalf("error toast %+v", n)
	}
	h.Advance(time.Minute)
	if h.Find("toasts/t1") == nil {
		t.Fatal("toast with negative duration hid")
	}
	// Clicking a toast keeps the focus where it was.
	h.Type("ab")
	if err := h.Click("toasts/t1/close"); err != nil || h.Find("toasts/t1") != nil || h.Focused() != "root/name" {
		t.Fatalf("close: %v focus %q", err, h.Focused())
	}

	// Above a modal: visible, clickable and open to Agents.
	h.do(func() { v.modal = true; h.w.invalidate(v) })
	h.Click("root/fail") // behind the modal: does nothing
	if h.Find("toasts/t2") != nil {
		t.Fatal("click went through the modal")
	}
	h.do(func() {
		cx := &Cx{w: h.w, view: v}
		cx.Toast(Toast{Text: "one", Duration: -1})
		cx.Toast(Toast{Text: "two", Duration: -1})
	})
	if err := h.Click("toasts/t2/close"); err != nil || h.Find("toasts/t2") != nil {
		t.Fatalf("toast above modal: %v", err)
	}
	if h.Focused() != "root/dlg/ok" {
		t.Fatalf("focus %q", h.Focused())
	}
	c, rev := agentHello(t, h, agent.CapInteract)
	if _, err := c.Act(agent.ActParams{Rev: rev, Target: "toasts/t3/close", Op: agent.OpActivate}); err != nil || h.Find("toasts/t3") != nil {
		t.Fatalf("agent dismiss: %v", err)
	}

	// At most five; DismissToast.
	var ids []string
	h.do(func() {
		cx := &Cx{w: h.w, view: v}
		for i := 0; i < 7; i++ {
			ids = append(ids, cx.Toast(Toast{Text: fmt.Sprint(i), Duration: -1}))
		}
	})
	var shown []string
	for _, c := range h.Tree().Children {
		if c.Role == "status" {
			shown = append(shown, c.Label)
		}
	}
	if !slices.Equal(shown, []string{"2", "3", "4", "5", "6"}) {
		t.Fatalf("shown %v", shown)
	}
	h.do(func() { (&Cx{w: h.w, view: v}).DismissToast(ids[6]) })
	if h.Find(ids[6]) != nil || h.Find(ids[5]) == nil {
		t.Fatal("DismissToast")
	}
	noErrors(t, h)
}

// Agents waiting for idle are not held up by a running spinner.
func TestIdleIgnoresAnimationFrames(t *testing.T) {
	v := &progressView{show: true, spinner: true}
	h := NewHeadless(v, HeadlessOptions{Width: 300, Height: 200, ManualClock: true})
	defer h.Close()
	var idle, busy bool
	h.do(func() {
		h.w.stepAnimation()
		idle = h.w.idle()
		h.w.invalidate(v)
		busy = !h.w.idle()
	})
	if !idle || !busy {
		t.Fatalf("idle with only an animation frame pending: %v; busy after invalidate: %v", idle, busy)
	}
}

// quadsIn returns the presented quads that overlap id.
func quadsIn(h *Headless, id string) []scene.Quad {
	var out []scene.Quad
	h.do(func() {
		f := h.w.presented
		r := f.byID.get(id).bounds
		p := scene.Rect{X: r.X * f.scale, Y: r.Y * f.scale, W: r.Width * f.scale, H: r.Height * f.scale}
		for _, q := range f.scene.Quads {
			if !q.Bounds.Intersect(p).Empty() {
				out = append(out, q)
			}
		}
	})
	return out
}

// D200: frames that only turn indicators repaint the presented frame: no
// Render, no list row, no layout, same semantics; the picture still moves.
func TestIndicatorFramesOnlyRepaint(t *testing.T) {
	rows := 0
	v := busyWindow(true, &rows)
	h := NewHeadless(v, HeadlessOptions{Width: 1280, Height: 800, ManualClock: true})
	defer h.Close()
	if !h.Animating() {
		t.Fatal("indicators do not animate")
	}
	counts := func() (int, int, int, uint64) {
		var r, l int
		h.do(func() { r, l = h.w.renders, h.w.layouts })
		return r, l, rows, h.Rev()
	}
	gen := func() (g uint64, repainted bool) {
		h.do(func() { g, repainted = h.w.presented.gen, h.w.presented.repainted })
		return
	}
	r0, l0, rows0, rev0 := counts()
	g0, _ := gen()
	spin0, sweep0 := quadsIn(h, "toolbar/spin"), quadsIn(h, "toolbar/sweep")
	spinChanged, sweepMoved := false, false
	const frames = 60
	last := g0
	for i := 0; i < frames; i++ {
		h.Advance(16 * time.Millisecond)
		// A frame is presented only when an indicator looks different
		// (D202), and then it is a repaint.
		if g, rp := gen(); g != last && (g != last+1 || !rp) {
			t.Fatalf("frame %d: gen %d after %d, repainted %v", i, g, last, rp)
		} else {
			last = g
		}
		spinChanged = spinChanged || !slices.Equal(quadsIn(h, "toolbar/spin"), spin0)
		sweepMoved = sweepMoved || !slices.Equal(quadsIn(h, "toolbar/sweep"), sweep0)
	}
	if last == g0 {
		t.Fatal("no frame presented")
	}
	if r, l, n, rev := counts(); r != r0 || l != l0 || n != rows0 || rev != rev0 {
		t.Fatalf("%d indicator frames: renders %d->%d layouts %d->%d rows %d->%d rev %d->%d",
			frames, r0, r, l0, l, rows0, n, rev0, rev)
	}
	if !spinChanged || !sweepMoved {
		t.Fatalf("picture did not move: spinner %v sweep %v", spinChanged, sweepMoved)
	}
	if !h.Animating() {
		t.Fatal("stopped animating")
	}

	// A color-only hover now repaints too. Explicit invalidation still builds
	// the frame, then indicator frames go back to repainting.
	if err := h.Hover("side/f3/c"); err != nil {
		t.Fatal(err)
	}
	_, l1, _, _ := counts()
	_, hoverRepaint := gen()
	if l1 != l0 || !hoverRepaint {
		t.Fatal("color-only hover did not repaint the indicator frame")
	}
	update(h, v, func() {})
	r2, l2, rows2, _ := counts()
	if r2 == r0 || l2 == l1 || rows2 == rows0 {
		t.Fatalf("invalidation did not rebuild: renders %d layouts %d rows %d", r2, l2, rows2)
	}
	h.Advance(100 * time.Millisecond)
	if _, rp := gen(); !rp {
		t.Fatal("indicator frames build again after an update")
	}
	if _, l3, rows3, _ := counts(); l3 > l2+1 || rows3 > rows2+30 {
		t.Fatalf("layouts %d->%d rows %d->%d after an update", l2, l3, rows2, rows3)
	}
	noErrors(t, h)
}

// Layout animations repaint with an indicator (D1065), and the frames
// repaint on once the glide ends.
func TestIndicatorRepaintWithMotion(t *testing.T) {
	order := []string{"a", "b"}
	v := newView(func(cx *Cx) Element {
		col := Div().ID("col").Column().Child(Spinner().ID("spin"))
		for _, k := range order {
			col.Child(Div().ID(k).Height(20).Background(red).AnimateLayout().Transition(200 * time.Millisecond))
		}
		return col
	})
	h := NewHeadless(v, HeadlessOptions{Width: 200, Height: 200, ManualClock: true, verifyIncremental: true})
	defer h.Close()
	update(h, v, func() { order = []string{"b", "a"} })
	var l0, l1 int
	var rp bool
	h.do(func() { l0 = h.w.layouts })
	h.Advance(50 * time.Millisecond)
	h.do(func() { l1, rp = h.w.layouts, h.w.presented.repainted })
	if l1 != l0 || !rp {
		t.Fatalf("gliding frame built (layouts %d->%d)", l0, l1)
	}
	h.Advance(300 * time.Millisecond) // the glide ends
	h.Advance(100 * time.Millisecond) // the spinner moves on
	h.do(func() { rp = h.w.presented.repainted })
	if !rp || !h.Animating() {
		t.Fatalf("after the glide: repainted %v animating %v", rp, h.Animating())
	}
	noErrors(t, h)
}

func TestSpinnerResolvedTextColor(t *testing.T) {
	var tint Value[Color]
	initial, changed, hover := RGB(0x224466), RGB(0x884422), RGB(0x448822)
	tint.Set(initial)
	bound := false
	view := newView(func(*Cx) Element {
		spin := Spinner().ID("spin").HoverStyle(func(s *Style) { s.TextColor(hover) })
		if bound {
			spin.TextColor(White).TextColorFrom(&tint)
		}
		return Div().TextColor(Black).Padding(8).Child(spin)
	})
	h := NewHeadless(view, HeadlessOptions{Width: 100, Height: 100, ManualClock: true, verifyIncremental: true})
	defer h.Close()
	check := func(want Color) {
		t.Helper()
		noErrors(t, h)
		if !slices.ContainsFunc(quadsIn(h, "spin"), func(q scene.Quad) bool {
			return q.Fill == toSceneColor(want, 1)
		}) {
			t.Fatalf("no leading dot painted in %v: %+v", want, h.w.presented.indParts)
		}
		h.do(func() {
			if h.w.indicatorsChanged(h.w.presented) {
				t.Error("same-phase comparison used a different spinner color")
			}
		})
	}
	check(h.app.theme.Accent)
	must(t, h.Hover("spin"))
	check(hover)
	h.LeaveWindow()
	check(h.app.theme.Accent)
	update(h, view, func() { bound = true })
	check(initial)
	layouts := h.w.layouts
	h.do(func() { tint.Set(changed) })
	check(changed)
	h.Advance(100 * time.Millisecond)
	check(changed)
	if h.w.layouts != layouts || !h.w.presented.repainted {
		t.Fatal("updating a spinner color or phase required layout")
	}
	must(t, h.Hover("spin"))
	check(hover)
	h.LeaveWindow()
	check(changed)
}

// D202: a spinner looks different ten times a second; the animation frames
// in between are neither painted nor presented, but frames keep coming.
func TestSpinnerSkipsUnchangedFrames(t *testing.T) {
	v := &progressView{show: true, spinner: true}
	h := NewHeadless(v, HeadlessOptions{Width: 300, Height: 200, ManualClock: true})
	defer h.Close()
	var g0, g1 uint64
	h.do(func() { g0 = h.w.presented.gen })
	for i := 0; i < 100; i++ { // one second at 100 Hz
		h.Advance(10 * time.Millisecond)
		if !h.Animating() {
			t.Fatalf("frame %d: stopped animating", i)
		}
	}
	h.do(func() { g1 = h.w.presented.gen })
	if n := g1 - g0; n < 9 || n > 11 {
		t.Fatalf("%d frames presented in a second, want about 10", n)
	}
	noErrors(t, h)
}

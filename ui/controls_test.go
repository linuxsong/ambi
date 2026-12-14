package ui

import (
	"encoding/json"
	"fmt"
	"image"
	"math"
	"slices"
	"strings"
	"testing"

	"github.com/linuxsong/ambi/agent"
	"github.com/linuxsong/ambi/internal/platform"
)

type controlsView struct {
	size   int
	on     bool
	volume float32
	sets   int
}

func (v *controlsView) Render(cx *Cx) Element {
	sizes := RadioGroup("size", v.size).Label("Size").
		OnSelect(func(cx *Cx, size int) { v.size = size })
	for i, s := range []string{"S", "M", "L"} {
		sizes.Child(Radio(fmt.Sprint("size", i), i).Text(s))
	}
	return Div().ID("root").Column().Gap(8).Padding(10).
		Child(sizes).
		Child(Checkbox("wifi", v.on).Text("Wi-Fi").Switch().OnToggle(func(cx *Cx, on bool) { v.on = on })).
		Child(Slider("vol", v.volume, 0, 10).Step(1).Width(216).Label("Volume").
			OnChange(func(cx *Cx, x float32) { v.volume = x; v.sets++ }))
}

func TestRadioSwitchSlider(t *testing.T) {
	v := &controlsView{volume: 3}
	h := NewHeadless(v, HeadlessOptions{Width: 400, Height: 300})
	defer h.Close()

	if err := h.Click("root/size/size2"); err != nil || v.size != 2 {
		t.Fatalf("radio click: %v size %d", err, v.size)
	}
	if n := h.Find("root/size/size2"); n.Role != "radio" || n.Checked == nil || !*n.Checked || n.Label != "L" {
		t.Fatalf("radio node %+v", n)
	}
	if err := h.Click("root/wifi"); err != nil || !v.on || h.Find("root/wifi").Role != "switch" {
		t.Fatalf("switch: %v on %v", err, v.on)
	}

	n := h.Find("root/vol")
	if n.Role != "slider" || n.Value != "3" {
		t.Fatalf("slider node %+v", n)
	}
	// Track: x from 8 (knob center at 0) to 216-8 (10).
	x0, y := n.Bounds[0], n.Bounds[1]+n.Bounds[3]/2
	h.Drag(x0+8+20, y, x0+8+200, y) // 20/200 -> 1, then 10
	if v.volume != 10 {
		t.Fatalf("after drag: %v", v.volume)
	}
	h.Focus("root/vol")
	for _, k := range []string{"left", "left", "home", "right", "end", "pagedown"} {
		if err := h.Press(k); err != nil {
			t.Fatal(err)
		}
	}
	if v.volume != 9 {
		t.Fatalf("after keys: %v", v.volume)
	}
	c := h.Agent()
	if _, err := c.Hello(agent.HelloParams{Client: "t", Capabilities: []string{agent.CapMutate}}); err != nil {
		t.Fatal(err)
	}
	obs, err := c.Observe(agent.ObserveParams{})
	if err != nil {
		t.Fatal(err)
	}
	val, _ := json.Marshal("4.4")
	if _, err := c.Act(agent.ActParams{Rev: obs.Rev, Target: "root/vol", Op: agent.OpSetValue, Value: val}); err != nil {
		t.Fatal(err)
	}
	if v.volume != 4 || h.Find("root/vol").Value != "4" {
		t.Fatalf("agent set_value: %v (%q)", v.volume, h.Find("root/vol").Value)
	}
}

// Agents cannot set a slider to NaN (ParseFloat accepts "NaN").
func TestSliderRejectsNaN(t *testing.T) {
	v := &controlsView{volume: 3}
	h := NewHeadless(v, HeadlessOptions{Width: 400, Height: 300})
	defer h.Close()
	c := h.Agent()
	if _, err := c.Hello(agent.HelloParams{Client: "t", Capabilities: []string{agent.CapMutate}}); err != nil {
		t.Fatal(err)
	}
	obs, err := c.Observe(agent.ObserveParams{})
	if err != nil {
		t.Fatal(err)
	}
	val, _ := json.Marshal("NaN")
	_, err = c.Act(agent.ActParams{Rev: obs.Rev, Target: "root/vol", Op: agent.OpSetValue, Value: val})
	if agent.ErrorCode(err) != agent.ErrBadRequest || v.volume != 3 {
		t.Fatalf("set_value NaN: %v, volume %v", err, v.volume)
	}
}

type sliderEndView struct {
	value    float32
	vertical bool
	endOnly  bool // no OnChange: the value shown does not move
	changes  int
	ends     []float32
}

func (v *sliderEndView) Render(cx *Cx) Element {
	s := Slider("vol", v.value, 0, 10).Step(1).Label("Volume").
		OnChangeEnd(func(cx *Cx, x float32) { v.ends = append(v.ends, x) })
	if !v.endOnly {
		s.OnChange(func(cx *Cx, x float32) { v.value = x; v.changes++ })
	}
	if v.vertical {
		s.Vertical().Height(216)
	} else {
		s.Width(216)
	}
	return Div().ID("root").Padding(10).Child(s)
}

// sliderAt returns the window point of value in the slider of sliderEndView:
// its 200px track maps 0..10 from half a knob inside it, from the left or,
// vertical, from the bottom.
func sliderAt(h *Headless, vertical bool, value float32) (x, y float32) {
	b := h.Find("root/vol").Bounds
	if vertical {
		return b[0] + b[2]/2, b[1] + b[3] - sliderKnob/2 - value*20
	}
	return b[0] + sliderKnob/2 + value*20, b[1] + b[3]/2
}

func pressKeys(t *testing.T, h *Headless, keys ...string) {
	t.Helper()
	for _, k := range keys {
		if err := h.Press(k); err != nil {
			t.Fatal(err)
		}
	}
}

func axAction(h *Headless, id, action string) {
	h.do(func() { (*platformHandler)(h.w).AXAction(id, action) })
}

func TestSliderExtremeRange(t *testing.T) {
	const limit float32 = 3e38
	var changes, ends []float32
	h := headless(t, newView(func(*Cx) Element {
		return Div().Child(Slider("wide", 0, -limit, limit).Width(216).Step(float32(math.Inf(1))).
			OnChange(func(_ *Cx, v float32) { changes = append(changes, v) }).
			OnChangeEnd(func(_ *Cx, v float32) { ends = append(ends, v) }))
	}))
	h.Focus("wide")
	pressKeys(t, h, "right", "pagedown")
	axAction(h, "wide", "decrement")
	b := h.Find("wide").Bounds
	x, y := b[0]+sliderKnob/2+150, b[1]+b[3]/2
	h.PressAt(x, y)
	h.ReleaseAt(x, y)
	span := 2 * float64(limit)
	step := float32(span / 100)
	want := []float32{step, -float32(span / 10), -step, limit / 2}
	if !slices.Equal(changes, want) || !slices.Equal(ends, want) {
		t.Fatalf("changes %v, ends %v, want %v", changes, ends, want)
	}
}

func TestSliderNonDivisibleEndpoints(t *testing.T) {
	for _, id := range []string{"s", "s/end"} {
		t.Run(id, func(t *testing.T) {
			var value float32
			var ends []float32
			h := headless(t, newView(func(*Cx) Element {
				if id == "s" {
					return Slider("s", value, 0, 10).Step(3).Width(216).
						OnChange(func(_ *Cx, v float32) { value = v }).
						OnChangeEnd(func(_ *Cx, v float32) { ends = append(ends, v) })
				}
				return RangeSlider("s", 0, value, 0, 10).Step(3).Width(216).
					OnChange(func(_ *Cx, _, v float32) { value = v }).
					OnChangeEnd(func(_ *Cx, _, v float32) { ends = append(ends, v) })
			}))
			h.Focus(id)
			pressKeys(t, h, "right", "right", "right", "right", "end", "end", "home")
			setDividerValue(t, h, id, "10")
			axAction(h, id, "increment")
			pressKeys(t, h, "home")
			b := mustBounds(t, h, "s")
			x, y := b.X+b.Width-sliderKnob/2, b.Y+b.Height/2
			h.PressAt(x, y)
			h.ReleaseAt(x, y)
			if want := []float32{3, 6, 9, 10, 10, 10, 0, 10, 10, 0, 10}; !slices.Equal(ends, want) || value != 10 {
				t.Fatalf("ends %v, want %v, final value %v", ends, want, value)
			}
			noErrors(t, h)
		})
	}
}

func TestSliderDragReplacementKeepsLastRequest(t *testing.T) {
	for _, kind := range []string{"Slider", "RangeSlider"} {
		t.Run(kind, func(t *testing.T) {
			var changes, ends [][2]float32
			var number float64
			change := func(_ *Cx, a, b float32) { changes = append(changes, [2]float32{a, b}) }
			end := func(_ *Cx, a, b float32) { ends = append(ends, [2]float32{a, b}) }
			h := headless(t, newView(func(*Cx) Element {
				if len(changes) > 0 {
					return NumberField("s", number).OnChange(func(_ *Cx, v float64) { number = v })
				}
				if kind == "Slider" {
					return Slider("s", 10, 0, 100).Step(10).Width(216).
						OnChange(func(cx *Cx, v float32) { change(cx, v, 0) }).
						OnChangeEnd(func(cx *Cx, v float32) { end(cx, v, 0) })
				}
				return RangeSlider("s", 20, 80, 0, 100).Step(10).Width(216).OnChange(change).OnChangeEnd(end)
			}))
			want := [][2]float32{{70, 0}}
			if kind == "RangeSlider" {
				want[0] = [2]float32{40, 80}
			}
			b := mustBounds(t, h, "s")
			x, y := b.X+sliderKnob/2+2*want[0][0], b.Y+b.Height/2
			h.PressAt(x, y)
			h.ReleaseAt(x, y)
			if !slices.Equal(changes, want) || len(ends) != 0 {
				t.Fatalf("changes %v, ends %v, want changes=%v and ends=[]", changes, ends, want)
			}
			h.Focus("s")
			pressKeys(t, h, "up")
			if number != 1 {
				t.Fatalf("replacement NumberField stepped to %v, want 1", number)
			}
			noErrors(t, h)
		})
	}
}

func TestSliderDragAcrossRebuildAndKindChange(t *testing.T) {
	var changes, ends [][2]float32
	var dual bool
	width := float32(216)
	v := newView(func(*Cx) Element {
		change := func(_ *Cx, a, b float32) { changes = append(changes, [2]float32{a, b}) }
		end := func(_ *Cx, a, b float32) { ends = append(ends, [2]float32{a, b}) }
		if dual {
			return RangeSlider("s", 20, 80, 0, 100).Width(width).Step(10).OnChange(change).OnChangeEnd(end)
		}
		return Slider("s", 10, 0, 100).Width(width).Step(10).
			OnChange(func(cx *Cx, v float32) { change(cx, v, 0) }).
			OnChangeEnd(func(cx *Cx, v float32) { end(cx, v, 0) })
	})
	h := headless(t, v)
	want := [][2]float32{{70, 0}, {40, 80}, {70, 0}}
	for _, request := range want {
		b := mustBounds(t, h, "s")
		x, y := b.X+sliderKnob/2+2*request[0], b.Y+b.Height/2
		h.PressAt(x, y)
		// A cancellation must not reinterpret the last pointer position
		// against the new width or use the unaccepted controlled value.
		update(h, v, func() { width = 116 })
		update(h, v, func() { dual, width = !dual, 216 })
		h.ReleaseAt(x, y)
	}
	if !slices.Equal(changes, want) || len(ends) != 0 {
		t.Fatalf("changes %v, ends %v, want changes=%v and ends=[]", changes, ends, want)
	}
	noErrors(t, h)
}

func TestSliderChangeEnd(t *testing.T) {
	v := &sliderEndView{value: 3}
	h := headless(t, v)
	// A drag reports each change, then the final value once on release.
	x0, y := sliderAt(h, false, 1)
	x1, _ := sliderAt(h, false, 8)
	h.Drag(x0, y, x1, y)
	if v.value != 8 || v.changes < 2 || !slices.Equal(v.ends, []float32{8}) {
		t.Fatalf("drag: value %v, %d changes, ends %v", v.value, v.changes, v.ends)
	}
	// A press released in place ends a change that changed nothing.
	v.changes, v.ends = 0, nil
	h.PressAt(x1, y)
	h.ReleaseAt(x1, y)
	if v.changes != 0 || !slices.Equal(v.ends, []float32{8}) {
		t.Fatalf("still press: %d changes, ends %v", v.changes, v.ends)
	}
	// Each handled key ends a change, even at a limit; other keys do not.
	v.ends = nil
	h.Focus("root/vol")
	pressKeys(t, h, "left", "end", "end", "a")
	if !slices.Equal(v.ends, []float32{7, 10, 10}) {
		t.Fatalf("keys: ends %v", v.ends)
	}
	// So do Agent set_value and assistive technologies' steps (the arrow
	// keys), which a disabled slider refuses.
	c := hello(t, h, agent.CapMutate)
	obs, err := c.Observe(agent.ObserveParams{})
	if err != nil {
		t.Fatal(err)
	}
	val, _ := json.Marshal("4.4")
	if _, err := c.Act(agent.ActParams{Rev: obs.Rev, Target: "root/vol", Op: agent.OpSetValue, Value: val}); err != nil {
		t.Fatal(err)
	}
	axAction(h, "root/vol", "increment")
	axAction(h, "root/vol", "increment")
	axAction(h, "root/vol", "decrement")
	if v.value != 5 || !slices.Equal(v.ends, []float32{7, 10, 10, 4, 5, 6, 5}) {
		t.Fatalf("agent and steps: value %v, ends %v", v.value, v.ends)
	}

	// Without OnChange, the end still reports where the user went.
	v = &sliderEndView{value: 3, endOnly: true}
	h = headless(t, v)
	h.Drag(x0, y, x1, y)
	if !slices.Equal(v.ends, []float32{8}) {
		t.Fatalf("end only: ends %v", v.ends)
	}
}

func TestSliderVertical(t *testing.T) {
	v := &sliderEndView{value: 3, vertical: true}
	h := headless(t, v)
	if b := h.Find("root/vol").Bounds; b[2] != 20 || b[3] != 216 {
		t.Fatalf("vertical slider bounds %v", b)
	}
	// The knob is centered where the pointer maps to its value, from the
	// bottom.
	knobAt := func(value float32) {
		t.Helper()
		var k Rect
		h.do(func() { k = h.w.presented.byID.get("root/vol").children[1].bounds })
		if x, y := sliderAt(h, true, value); k.X+k.Width/2 != x || k.Y+k.Height/2 != y {
			t.Fatalf("knob at %v, want %v centered at %v,%v", k, value, x, y)
		}
	}
	knobAt(3)
	x, y := sliderAt(h, true, 7)
	h.PressAt(x, y)
	h.ReleaseAt(x, y)
	if v.value != 7 || !slices.Equal(v.ends, []float32{7}) {
		t.Fatalf("press: value %v, ends %v", v.value, v.ends)
	}
	knobAt(7)
	x0, y0 := sliderAt(h, true, 7)
	_, y1 := sliderAt(h, true, 2)
	h.Drag(x0, y0, x0, y1)
	if v.value != 2 {
		t.Fatalf("drag down: %v", v.value)
	}
	// Up increases, as does an assistive increment.
	h.Focus("root/vol")
	pressKeys(t, h, "up", "up", "down")
	axAction(h, "root/vol", "increment")
	if v.value != 4 {
		t.Fatalf("keys: %v", v.value)
	}
}

// Range controls publish their bounds, and accessibility can step them;
// Agents below Sensitive see neither of a private one. A split's maximum
// depends on its layout and is left out.
func TestRangeControlBounds(t *testing.T) {
	v := newView(func(cx *Cx) Element {
		return Div().ID("root").Column().AlignItems(Start).Child(
			Slider("vol", 3, 0, 10).Width(216),
			RangeSlider("price", 20, 60, 0, 100).Width(216),
			Split("split", Pane("a", Text("a")).Size(80).MinSize(40), Pane("b", Text("b")).MinSize(60)).Width(300).Height(40),
			Div().ID("secret").Private().Child(Slider("level", 1, 0, 5).Width(100)),
			Button("ok", "OK").OnClick(func(cx *Cx) {}))
	})
	h := headless(t, v)
	noErrors(t, h)
	h.Run(func(a *App) { a.SetAgentCapability(Sensitive) })
	bounds := func(n *agent.Node) string {
		s := func(v *float64) string {
			if v == nil {
				return "nil"
			}
			return fmt.Sprint(*v)
		}
		return s(n.Min) + ".." + s(n.Max)
	}
	for id, want := range map[string]string{
		"root/vol": "0..10", "root/price/start": "0..60", "root/price/end": "20..100",
		"root/split/a-divider": "40..nil", "root/secret/level": "0..5", "root/ok": "nil..nil",
	} {
		if got := bounds(h.Find(id)); got != want {
			t.Errorf("%s: bounds %s, want %s", id, got, want)
		}
	}
	for _, cp := range []string{agent.CapMutate, agent.CapSensitive} {
		obs, err := hello(t, h, cp).Observe(agent.ObserveParams{Root: "root/secret/level"})
		if err != nil {
			t.Fatal(err)
		}
		if got, want := bounds(obs.Tree), map[bool]string{false: "nil..nil", true: "0..5"}[cp == agent.CapSensitive]; got != want {
			t.Errorf("%s: private slider bounds %s, want %s", cp, got, want)
		}
	}

	p := &axWindow{}
	var f *frame
	h.do(func() {
		w := h.w
		w.plat, w.surface = p, &countingSurface{}
		defer func() { w.plat, w.surface, w.needsFrame = nil, nil, false }()
		w.invalidate(w.root)
		w.produceFrame(true)
		f = w.presented
		checkSemantics(t, f, w.focus, presentedEntry(f))
	})
	actions := map[string][]string{}
	var walk func(*platform.AXNode)
	walk = func(n *platform.AXNode) {
		actions[n.ID] = n.Actions
		for _, c := range n.Children {
			walk(c)
		}
	}
	walk(f.ax)
	for id, want := range map[string]string{
		"root/vol":             "focus set_value increment decrement",
		"root/price/end":       "focus set_value increment decrement",
		"root/split/a-divider": "focus set_value increment decrement",
		"root/ok":              "press focus",
	} {
		if got := strings.Join(actions[id], " "); got != want {
			t.Errorf("%s: accessibility actions %q, want %q", id, got, want)
		}
	}

	// Steps press the control's arrow keys: a split's moves 10.
	resized := float32(0)
	v = newView(func(cx *Cx) Element {
		return Split("split",
			Pane("a", Text("a")).Size(80).OnResize(func(cx *Cx, px float32) { resized = px }),
			Pane("b", Text("b")),
		).Width(300).Height(40)
	})
	h = headless(t, v)
	axAction(h, "split/a-divider", "increment")
	if resized != 90 {
		t.Fatalf("split increment: %v", resized)
	}
	axAction(h, "split/a-divider", "decrement")
	if resized != 70 {
		t.Fatalf("split decrement: %v", resized)
	}
}

// Like a checkbox's, the visible text of a switch or radio button is its
// label, not a separate text node.
func TestSwitchAndRadioTextIsTheLabel(t *testing.T) {
	v := &controlsView{}
	h := NewHeadless(v, HeadlessOptions{Width: 400, Height: 300})
	defer h.Close()
	for _, id := range []string{"root/wifi", "root/size/size0"} {
		n := h.Find(id)
		if n == nil || n.Label == "" || len(n.Children) != 0 {
			t.Fatalf("%s: %+v", id, n)
		}
	}
}

func TestRadioContentCleared(t *testing.T) {
	var content Element = Column(Text("Custom"))
	v := newView(func(*Cx) Element {
		return RadioGroup("group", true).Child(Radio("radio", true).Text("Default").Content(content))
	})
	h := headless(t, v)
	if got := presentedNode(h, "group/radio"); len(got.children) != 1 || got.children[0].kind != kindDiv {
		t.Fatal("expected one custom content child")
	}
	var typedNil *DivElement
	for _, cleared := range []Element{nil, typedNil} {
		update(h, v, func() { content = cleared })
		got := presentedNode(h, "group/radio")
		if len(got.children) != 2 || got.children[0].bounds.Width != 16 ||
			got.children[0].kind != kindDiv || got.children[1].text != "Default" {
			t.Fatal("cleared content did not restore the radio dot and text")
		}
	}
	noErrors(t, h)
}

// Radio content replaces the default button and text. The radio button stays
// one semantic node, and its content must not take input.
func TestRadioContent(t *testing.T) {
	selected, invalid := 0, false
	preview := NewImage(image.NewRGBA(image.Rect(0, 0, 4, 4)))
	v := newView(func(cx *Cx) Element {
		root := RadioGroup("root", selected).Row().Gap(8).Padding(10).
			OnSelect(func(cx *Cx, theme int) { selected = theme })
		for i, name := range []string{"System", "Light", "Dark"} {
			r := Radio(fmt.Sprint("theme", i), i).Padding(6).
				Content(Column(Div().ID("preview").Child(Image(preview).Label(name+" preview").Size(40)), Text(name)).Gap(4))
			if i == 2 {
				r.Label("Dark theme")
			}
			root.Child(r)
		}
		if invalid {
			root.Child(Radio("bad", 99).Content(Button("more", "More")))
		}
		return root
	})
	h := headless(t, v)
	noErrors(t, h)

	n := h.Find("root/theme1")
	if n == nil || n.Role != "radio" || n.Label != "Light" || n.Checked == nil || *n.Checked || len(n.Children) != 0 {
		t.Fatalf("content radio %+v", n)
	}
	if n := h.Find("root/theme2"); n == nil || n.Label != "Dark theme" {
		t.Fatalf("labeled content radio %+v", n)
	}
	h.ClickAt(n.Bounds[0]+10, n.Bounds[1]+10) // on the preview image
	if n := h.Find("root/theme1"); selected != 1 || n.Checked == nil || !*n.Checked {
		t.Fatalf("click on content: selected %d, node %+v", selected, n)
	}
	h.Focus("root/theme2")
	if err := h.Press("space"); err != nil || selected != 2 {
		t.Fatalf("space: %v, selected %d", err, selected)
	}

	update(h, v, func() { invalid = true })
	errs := h.Errors()
	if len(errs) == 0 || !strings.Contains(errs[len(errs)-1].Error(), `contains "root/bad/more", which takes input`) {
		t.Fatalf("errors %v", errs)
	}
	if h.Find("root/bad") != nil {
		t.Fatal("presented a radio button with interactive content")
	}
}

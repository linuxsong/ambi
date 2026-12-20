package ui

import (
	"encoding/json"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/linuxsong/ambi/agent"
)

func TestToggleButton(t *testing.T) { inModes(t, testToggleButton) }

func testToggleButton(t *testing.T, headless func(*testing.T, View) *Headless) {
	bold := false
	v := newView(func(cx *Cx) Element {
		return Div().ID("root").Row().Child(
			Button("bold", "B").Label("Bold").Checked(bold).OnToggle(func(cx *Cx, c bool) { bold = c }),
			Button("plain", "Plain").OnClick(func(cx *Cx) {}),
		)
	})
	h := headless(t, v)
	n := h.Find("root/bold")
	if n.Role != "button" || n.Checked == nil || *n.Checked || !slices.Contains(n.Actions, agent.OpToggle) {
		t.Fatalf("toggle button %+v", n)
	}
	if p := h.Find("root/plain"); p.Checked != nil || slices.Contains(p.Actions, agent.OpToggle) {
		t.Fatalf("push button %+v", p)
	}
	if ax := findAX(presentAX(t, h), "root/bold"); ax == nil || ax.Checked != 0 {
		t.Fatalf("accessibility checked %+v", ax)
	}
	if err := h.Click("root/bold"); err != nil {
		t.Fatal(err)
	}
	if n := h.Find("root/bold"); !bold || n.Checked == nil || !*n.Checked {
		t.Fatalf("after a click: bold %v, %+v", bold, n)
	}
	h.Focus("root/bold")
	h.Press("space")
	if bold {
		t.Fatal("Space did not toggle the button off")
	}
	c, rev := agentHello(t, h, agent.CapMutate)
	if _, err := c.Act(agent.ActParams{Rev: rev, Target: "root/bold", Op: agent.OpToggle}); err != nil || !bold {
		t.Fatalf("Agent toggle: %v, bold %v", err, bold)
	}
	noErrors(t, h)
}

type segmentedView struct {
	sel      string
	log      []string
	disabled bool
}

func (v *segmentedView) Render(cx *Cx) Element {
	return Div().ID("root").Column().Child(
		Button("before", "Before"),
		Segmented("view", v.sel).Label("View").Disabled(v.disabled).
			Option("list", "List").Option("grid", "Grid").Option("cols", "Columns").
			OnSelect(func(cx *Cx, key string) {
				v.sel = key
				v.log = append(v.log, key)
			}),
		Button("after", "After"),
	)
}

func TestSegmented(t *testing.T) { inModes(t, testSegmented) }

func testSegmented(t *testing.T, headless func(*testing.T, View) *Headless) {
	v := &segmentedView{sel: "grid"}
	h := headless(t, v)
	g := h.Find("root/view")
	if g.Role != "radiogroup" || g.Label != "View" || len(g.Children) != 3 {
		t.Fatalf("segmented control %+v", g)
	}
	for i, want := range []struct{ label, checked string }{{"List", "false"}, {"Grid", "true"}, {"Columns", "false"}} {
		c := g.Children[i]
		if c.Role != "radio" || c.Label != want.label || c.Checked == nil || (*c.Checked) != (want.checked == "true") || len(c.Children) != 0 {
			t.Fatalf("option %d: %+v", i, c)
		}
	}
	// One Tab stop, the selected option; arrows move and select.
	h.Focus("root/before")
	h.Press("tab")
	if f := h.Focused(); f != "root/view/grid" {
		t.Fatalf("Tab into the control: %q", f)
	}
	h.Press("right")
	h.Press("right")
	if f := h.Focused(); f != "root/view/list" || v.sel != "list" {
		t.Fatalf("arrows: focus %q, selected %q", f, v.sel)
	}
	h.Press("tab")
	if f := h.Focused(); f != "root/after" {
		t.Fatalf("Tab out of the control: %q", f)
	}
	// Clicking the selected option reports nothing; Agents pick with
	// activate.
	if err := h.Click("root/view/list"); err != nil {
		t.Fatal(err)
	}
	c, rev := agentHello(t, h, agent.CapMutate)
	if _, err := c.Act(agent.ActParams{Rev: rev, Target: "root/view/cols", Op: agent.OpActivate}); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(v.log, []string{"cols", "list", "cols"}) {
		t.Fatalf("selections %v", v.log)
	}
	// A disabled control takes no focus.
	v.disabled = true
	h.do(func() { h.w.invalidate(h.w.root) })
	h.Settle()
	h.Focus("root/before")
	h.Press("tab")
	if f := h.Focused(); f != "root/after" {
		t.Fatalf("Tab over a disabled control: %q", f)
	}
	noErrors(t, h)
}

// inModes runs test with plain headless windows and with ones checking
// every incremental frame against a full rebuild.
func inModes(t *testing.T, test func(t *testing.T, headless func(*testing.T, View) *Headless)) {
	inModesWith(t, HeadlessOptions{}, test)
}

// inModesWith is inModes with options (Width and Height are set).
func inModesWith(t *testing.T, opts HeadlessOptions, test func(t *testing.T, headless func(*testing.T, View) *Headless)) {
	opts.Width, opts.Height = 400, 300
	for _, verify := range []bool{false, true} {
		name := "plain"
		if verify {
			name = "verify"
		}
		o := opts
		o.verifyIncremental = verify
		t.Run(name, func(t *testing.T) {
			test(t, func(t *testing.T, v View) *Headless {
				h := NewHeadless(v, o)
				t.Cleanup(h.Close)
				return h
			})
		})
	}
}

type numberView struct {
	port, ratio, free float64
	changes           int
	keys              []string
	readOnly          bool
}

func (v *numberView) Render(cx *Cx) Element {
	return Div().ID("root").Column().OnKeyDown(func(cx *Cx, e KeyEvent) bool {
		v.keys = append(v.keys, string(e.Key))
		return false
	}).Child(
		Field("Port", NumberField("port", v.port).Min(1).Max(65535).ReadOnly(v.readOnly).
			OnChange(func(cx *Cx, x float64) { v.port, v.changes = x, v.changes+1 })),
		NumberField("ratio", v.ratio).Label("Ratio").Step(0.1).Max(1).
			OnChange(func(cx *Cx, x float64) { v.ratio = x }),
		NumberField("free", v.free).Label("Free").Precision(2).
			OnChange(func(cx *Cx, x float64) { v.free = x }),
	)
}

func TestNumberFieldKeys(t *testing.T) { inModes(t, testNumberFieldKeys) }

func testNumberFieldKeys(t *testing.T, headless func(*testing.T, View) *Headless) {
	v := &numberView{port: 8080, ratio: 0.2, free: 1.005}
	h := headless(t, v)
	n := h.Find("root/port")
	if n.Role != "spinbutton" || n.Label != "Port" || n.Value != "8080" || n.Min == nil || *n.Min != 1 ||
		n.Max == nil || *n.Max != 65535 || !slices.Contains(n.Actions, agent.OpSetValue) {
		t.Fatalf("number field %+v", n)
	}
	if h.Find("root/port-increment") != nil || h.Find("root/port-decrement") != nil {
		t.Fatal("step buttons are semantic nodes")
	}
	var order []string
	h.do(func() { order = nodeIDs(h.w.presented.focusOrder()) })
	if want := []string{"root/port", "root/ratio", "root/free"}; !slices.Equal(order, want) {
		t.Fatalf("tab order %v, want %v (step buttons are not Tab stops)", order, want)
	}
	ax := presentAX(t, h)
	for _, id := range []string{"root/port", "root/free"} { // bounded or not
		if a := findAX(ax, id); a == nil || !slices.Contains(a.Actions, "increment") || !slices.Contains(a.Actions, "decrement") {
			t.Fatalf("accessibility of %s: %+v", id, a)
		}
	}
	h.Focus("root/port")
	for _, c := range []struct {
		key  string
		want float64
	}{{"up", 8081}, {"pageup", 8091}, {"down", 8090}, {"pagedown", 8080}, {"home", 1}, {"end", 65535}, {"up", 65535}} {
		h.Press(c.key)
		if v.port != c.want || h.Find("root/port").Value != strconv.FormatFloat(c.want, 'f', -1, 64) {
			t.Fatalf("%s: value %v, text %q; want %v", c.key, v.port, h.Find("root/port").Value, c.want)
		}
	}
	// Steps are rounded to the step's decimals, not 0.30000000000000004.
	h.Focus("root/ratio")
	h.Press("up")
	if v.ratio != 0.3 {
		t.Fatalf("0.2 + 0.1 = %v", v.ratio)
	}
	h.Press("up")
	h.Press("up")
	h.Press("up")
	h.Press("up")
	h.Press("up")
	h.Press("up")
	h.Press("up")
	h.Press("up")
	if v.ratio != 1 {
		t.Fatalf("stepping past the maximum: %v", v.ratio)
	}
	// Without a minimum, Home moves the caret; the precision shows two
	// digits but the unedited value is not rounded behind the app's back.
	h.Focus("root/free")
	if got := h.Find("root/free").Value; got != "1.00" && got != "1.01" {
		t.Fatalf("precision 2 shows %q", got)
	}
	h.Press("home")
	h.Press("tab")
	if v.free != 1.005 {
		t.Fatalf("an unedited field changed the value to %v", v.free)
	}
	noErrors(t, h)
}

func TestNumberFieldEditing(t *testing.T) { inModes(t, testNumberFieldEditing) }

func testNumberFieldEditing(t *testing.T, headless func(*testing.T, View) *Headless) {
	v := &numberView{port: 8080}
	h := headless(t, v)
	h.Focus("root/port")
	h.Press("mod-a")
	h.Type("123")
	if v.port != 8080 || v.changes != 0 {
		t.Fatalf("typing changed the value to %v", v.port)
	}
	h.Press("enter")
	if v.port != 123 || !slices.Contains(v.keys, "enter") {
		t.Fatalf("Enter: value %v, keys %v (Enter submits as in text fields)", v.port, v.keys)
	}
	// Leaving the field commits; out of range clamps.
	h.Press("mod-a")
	h.Type("99999")
	h.Press("tab")
	if v.port != 65535 || h.Find("root/port").Value != "65535" {
		t.Fatalf("blur: value %v, text %q", v.port, h.Find("root/port").Value)
	}
	// Text that is not a number reverts.
	changes := v.changes
	h.Focus("root/port")
	h.Press("mod-a")
	h.Type("12a")
	h.Press("tab")
	if v.port != 65535 || v.changes != changes || h.Find("root/port").Value != "65535" {
		t.Fatalf("invalid text: value %v, text %q", v.port, h.Find("root/port").Value)
	}
	// The step buttons step from the typed text and focus the field.
	h.Focus("root/ratio")
	if err := h.Click("root/port-decrement"); err != nil {
		t.Fatal(err)
	}
	if v.port != 65534 || h.Focused() != "root/port" {
		t.Fatalf("step button: value %v, focus %q", v.port, h.Focused())
	}
	h.Press("mod-a")
	h.Type("10")
	changes = v.changes
	if err := h.Click("root/port-increment"); err != nil {
		t.Fatal(err)
	}
	if v.port != 11 || v.changes != changes+1 {
		t.Fatalf("step button after typing: %v, changes %d", v.port, v.changes-changes)
	}
	// Agents set text that is a number, clamped.
	c, rev := agentHello(t, h, agent.CapMutate)
	set := func(s string) error {
		val, _ := json.Marshal(s)
		_, err := c.Act(agent.ActParams{Rev: rev, Target: "root/port", Op: agent.OpSetValue, Value: val})
		rev = h.Rev()
		return err
	}
	if err := set(" 42 "); err != nil || v.port != 42 {
		t.Fatalf("set_value 42: %v, %v", err, v.port)
	}
	if err := set("0"); err != nil || v.port != 1 {
		t.Fatalf("set_value 0: %v, %v", err, v.port)
	}
	for _, bad := range []string{"x", "Inf", "NaN", "0x10", "1,5", ""} {
		if err := set(bad); agent.ErrorCode(err) != agent.ErrBadRequest || v.port != 1 {
			t.Fatalf("set_value %q: %v, %v", bad, err, v.port)
		}
	}
	noErrors(t, h)
}

func TestNumberFieldStepButtonDraft(t *testing.T) {
	inModes(t, func(t *testing.T, headless func(*testing.T, View) *Headless) {
		value := 5.0
		var changes []float64
		h := headless(t, newView(func(*Cx) Element {
			return Div().ID("row").Focusable().Child(
				NumberField("n", value).Min(1).Max(10).Disabled(value == 10).OnChange(func(_ *Cx, next float64) {
					value = next
					changes = append(changes, next)
				}),
			)
		}))
		h.Focus("row/n")
		must(t, h.Press("mod-a"))
		h.Type("99")
		p, err := h.center("row/n-decrement")
		must(t, err)
		h.PressAt(p.X, p.Y)
		if len(changes) != 0 || h.Focused() != "row/n" {
			t.Fatalf("press committed the draft: changes %v, focus %q", changes, h.Focused())
		}
		h.ReleaseAt(0, 0)
		if text, _, _ := h.FieldText("row/n"); text != "99" || len(changes) != 0 {
			t.Fatalf("cancelled step: text %q, changes %v", text, changes)
		}
		must(t, h.Click("row/n-decrement"))
		if !slices.Equal(changes, []float64{10}) {
			t.Fatalf("step from 99: changes %v, want [10]", changes)
		}
		h.ClickAt(p.X, p.Y)
		if len(changes) != 1 || h.Focused() == "row/n" {
			t.Fatalf("disabled step: changes %v, focus %q", changes, h.Focused())
		}
		noErrors(t, h)
	})
}

func TestNumberFieldReadOnly(t *testing.T) { inModes(t, testNumberFieldReadOnly) }

func testNumberFieldReadOnly(t *testing.T, headless func(*testing.T, View) *Headless) {
	v := &numberView{port: 80, readOnly: true}
	h := headless(t, v)
	if _, err := h.center("root/port-increment"); err == nil {
		t.Fatal("a read-only field shows step buttons")
	}
	h.Focus("root/port")
	h.Press("up")
	h.Press("tab")
	if v.port != 80 || v.changes != 0 {
		t.Fatalf("a read-only field changed to %v", v.port)
	}
	if a := findAX(presentAX(t, h), "root/port"); a == nil || slices.Contains(a.Actions, "increment") {
		t.Fatalf("read-only accessibility %+v", a)
	}
}

type selectView struct {
	sel        int
	searchable bool
	changes    []int
}

var fruits = []string{"Apple", "Apricot", "Banana", "Blueberry", "Cherry"}

func (v *selectView) Render(cx *Cx) Element {
	s := SelectStrings("fruit", fruits).SelectedKey(fruits[v.sel]).Label("Fruit").OnSelect(func(cx *Cx, _ string, item string) {
		i := slices.Index(fruits, item)
		v.sel = i
		v.changes = append(v.changes, i)
	})
	if v.searchable {
		s.Searchable()
	}
	return Div().ID("root").Column().Child(Button("before", "Before"), s, Button("after", "After"))
}

func TestSelectTypeahead(t *testing.T) {
	inModesWith(t, HeadlessOptions{ManualClock: true}, testSelectTypeahead)
}

func testSelectTypeahead(t *testing.T, headless func(*testing.T, View) *Headless) {
	v := &selectView{}
	h := headless(t, v)
	h.Focus("root/fruit")
	type step = struct {
		key   string
		pause time.Duration
		want  int
	}
	steps := []step{
		{"b", 0, 2},                     // Banana
		{"b", 0, 3},                     // the same letter again: the next one, Blueberry
		{"b", 0, 2},                     // wraps
		{"shift-c", 2 * time.Second, 4}, // after a pause, a new prefix; Shift is allowed
		{"a", 2 * time.Second, 0},       // wraps to Apple
		{"p", 0, 0},                     // "ap": Apple still matches
		{"r", 0, 1},                     // "apr": Apricot
		{"z", 2 * time.Second, 1},       // no match: unchanged
		{"down", 0, 1},                  // opens popup and highlights Banana without committing
		{"enter", 0, 2},                 // Enter confirms Banana and closes
		{"b", 2 * time.Second, 3},       // from Banana, the next "b"
		{"a", 0, 2},                     // "ba": back to Banana
	}
	for _, s := range steps {
		h.Advance(s.pause)
		must(t, h.Press(s.key))
		if v.sel != s.want {
			t.Fatalf("after %q: selected %d (%s), want %d", s.key, v.sel, fruits[v.sel], s.want)
		}
	}
	if n := h.Find("root/fruit"); n.Expanded != nil && *n.Expanded {
		t.Fatal("typing opened the list")
	}
	// Space does not start a prefix: it opens the list.
	h.Advance(2 * time.Second)
	must(t, h.Press("space"))
	if n := h.Find("root/fruit"); n.Expanded == nil || !*n.Expanded || v.sel != 2 {
		t.Fatalf("Space: %+v, selected %d", n, v.sel)
	}
	// Typing in the open list moves the highlight without committing; Enter confirms.
	must(t, h.Press("c"))
	if v.sel != 2 {
		t.Fatalf("open list typeahead must not commit before Enter: selected %d", v.sel)
	}
	if ax := findAX(presentAX(t, h), "root/fruit"); ax == nil || ax.ActiveDescendantID == "" {
		t.Fatalf("open list typeahead missing ActiveDescendantID: %+v", ax)
	}
	must(t, h.Press("enter"))
	if v.sel != 4 {
		t.Fatalf("Enter after open list typeahead: selected %d, want 4", v.sel)
	}
	noErrors(t, h)
}

func TestSelectOptionContent(t *testing.T) {
	inModesWith(t, HeadlessOptions{ManualClock: true}, func(t *testing.T, headless func(*testing.T, View) *Headless) {
		selected := 0
		var states [3]OptionState
		var rendered []int
		options := []string{"Apple", "Banana", "Cherry"}
		v := newView(func(*Cx) Element {
			return Div().Column().Child(SelectStrings("fruit", options).SelectedKey(options[selected]).Width(180).
				OptionContent(func(cx *Cx, item string, state OptionState) Element {
					i := slices.Index(options, item)
					states[i] = state
					rendered = append(rendered, i)
					return Row(Text("Custom "+strconv.Itoa(i)).ID("custom"), Div().Size(8).Background(cx.Theme().Accent)).Height(42)
				}).
				OnSelect(func(_ *Cx, _ string, item string) { selected = slices.Index(options, item) }))
		})
		h := headless(t, v)
		const id = "fruit"
		if len(rendered) == 0 || slices.ContainsFunc(rendered, func(i int) bool { return i != selected }) {
			t.Fatalf("closed content builder indexes = %v, want only %d", rendered, selected)
		}
		if states[0] != (OptionState{Selected: true}) || h.Find(id).Value != "Apple" ||
			presentedNode(h, id+"/custom").text != "Custom 0" || h.Find(id+"/custom") != nil {
			t.Fatalf("closed state = %+v, semantic node = %+v", states[0], h.Find(id))
		}
		h.Focus(id)
		pressKeys(t, h, "b")
		if selected != 1 || h.Find(id).Value != "Banana" {
			t.Fatalf("typeahead chose %d, value %q", selected, h.Find(id).Value)
		}
		pressKeys(t, h, "enter")
		h.Advance(time.Second)
		optsNode := h.Find(id + "/options")
		if optsNode == nil || optsNode.Role != string(RoleListBox) || len(optsNode.Children) != len(options) {
			t.Fatalf("options node = %+v", optsNode)
		}
		for i, option := range options {
			rowID := optsNode.Children[i].ID
			if got := h.Find(rowID); got == nil || got.Role != string(RoleOption) || got.Label != option || len(got.Children) != 0 {
				t.Fatalf("option %d semantics = %+v, want RoleOption label %q without children", i, got, option)
			}
			if got := presentedNode(h, rowID).bounds.Height; got != 42 {
				t.Fatalf("option %d height = %g, want 42", i, got)
			}
			if want := (OptionState{Selected: i == selected, Highlighted: i == selected}); states[i] != want {
				t.Fatalf("option %d state = %+v, want %+v", i, states[i], want)
			}
		}
		row1ID := optsNode.Children[1].ID
		if n := presentedNode(h, row1ID+"/custom"); n.ts.color != h.app.theme.Accent {
			t.Fatalf("selected content color = %v, want accent %v", n.ts.color, h.app.theme.Accent)
		}
		pressKeys(t, h, "down")
		if selected != 1 || states[2] != (OptionState{Highlighted: true}) || states[1] != (OptionState{Selected: true}) {
			t.Fatalf("open down moved highlight: selected=%d states=%+v", selected, states)
		}
		pressKeys(t, h, "enter")
		if selected != 2 {
			t.Fatalf("enter chose %d, want 2", selected)
		}
		pressKeys(t, h, "enter")
		h.Advance(time.Second)
		row0ID := h.Find(id + "/options").Children[0].ID
		must(t, h.Click(row0ID+"/custom"))
		if selected != 0 {
			t.Fatalf("click on content chose %d, want 0", selected)
		}
		noErrors(t, h)
	})
}

// Hover follows the same full-build path as the standard animated popup.
func TestSelectOptionContentHover(t *testing.T) {
	inModesWith(t, HeadlessOptions{ManualClock: true}, func(t *testing.T, headless func(*testing.T, View) *Headless) {
		for _, searchable := range []bool{false, true} {
			name := "plain options"
			if searchable {
				name = "filtered options"
			}
			t.Run(name, func(t *testing.T) {
				options := []string{"Apple", "Banana", "Basil", "Cherry"}
				shown := []int{0, 1, 2, 3}
				want := OptionState{Selected: true, Highlighted: true}
				if searchable {
					shown = []int{1, 2}
					want.Query = "ba"
				}
				run := func(custom bool) [2]uint64 {
					t.Helper()
					type call struct {
						pass  uint64
						index int
						state OptionState
					}
					var calls []call
					v := newView(func(*Cx) Element {
						s := SelectStrings("fruit", options).SelectedKey(options[1]).Width(180)
						if searchable {
							s.Searchable()
						}
						if custom {
							s.ValueContent(func(*Cx, []string) Element {
								return Text(options[1]).Truncate().MinWidth(0)
							}).OptionContent(func(cx *Cx, item string, state OptionState) Element {
								index := slices.Index(options, item)
								calls = append(calls, call{cx.w.passSeq, index, state})
								return Text(item).Truncate()
							})
						}
						return Div().Column().Child(s)
					})
					h := headless(t, v)
					defer h.Close()
					h.Focus("fruit")
					pressKeys(t, h, "enter")
					if searchable {
						h.Type("ba")
					}
					h.Advance(time.Second)
					opts := h.Find("fruit/options")
					var row1ID, row2ID string
					for _, c := range opts.Children {
						switch c.Label {
						case "Banana":
							row1ID = c.ID
						case "Basil":
							row2ID = c.ID
						}
					}
					must(t, h.Hover(row1ID))

					var builds [2]uint64
					for move, target := range []string{row2ID, row1ID} {
						var before, after uint64
						h.do(func() { before = h.w.passSeq })
						calls = calls[:0]
						must(t, h.Hover(target))
						h.do(func() { after = h.w.passSeq })
						builds[move] = after - before
						if builds[move] == 0 {
							t.Fatalf("moving to %s did not rebuild the animated popup", target)
						}
						if custom {
							if len(calls) != int(builds[move])*len(shown) {
								t.Fatalf("%d build passes produced calls %v, want one call per shown row per pass", builds[move], calls)
							}
							for offset, got := range calls {
								index := shown[offset%len(shown)]
								state := OptionState{}
								if searchable {
									state.Query = "ba"
								}
								if index == 1 {
									state = want
								}
								if expected := (call{before + 1 + uint64(offset/len(shown)), index, state}); got != expected {
									t.Errorf("call %d = %+v, want %+v", offset, got, expected)
								}
							}
						}
					}
					noErrors(t, h)
					return builds
				}
				if plain, custom := run(false), run(true); custom != plain {
					t.Fatalf("hover builds per move: custom %v, default %v", custom, plain)
				}
			})
		}
	})
}

func TestSelectValueContent(t *testing.T) {
	inModes(t, func(t *testing.T, headless func(*testing.T, View) *Headless) {
		selectedKey, optionCalls, valueCalls := "Apple", 0, 0
		override := false
		v := newView(func(*Cx) Element {
			selectBox := SelectStrings("fruit", []string{"Apple"}).SelectedKey(selectedKey).Width(115).
				OptionContent(func(_ *Cx, _ string, _ OptionState) Element {
					optionCalls++
					return Div().ID("option").Size(250).Background(red)
				})
			if override {
				selectBox.ValueContent(func(_ *Cx, selected []string) Element {
					valueCalls++
					if len(selected) != 1 || selected[0] != selectedKey {
						t.Errorf("value builder: selected %v, want [%q]", selected, selectedKey)
					}
					return Text("Override").ID("value")
				})
			}
			return Div().Column().Child(selectBox)
		})
		h := headless(t, v)
		const id = "fruit"
		trigger := presentedNode(h, id)
		box, visual := trigger.children[0], presentedNode(h, id+"/option")
		if optionCalls == 0 || visual == nil || trigger.bounds.Height != h.app.theme.ControlHeight ||
			box.bounds.Intersect(trigger.bounds) != box.bounds || visual.clip != box.bounds ||
			box.bounds.X+box.bounds.Width > trigger.children[1].bounds.X {
			t.Fatalf("custom trigger or its clip is incorrect: trigger = %v, box = %v, visual = %+v", trigger.bounds, box.bounds, visual)
		}
		before := optionCalls
		update(h, v, func() { override = true })
		if valueCalls == 0 || optionCalls != before || presentedNode(h, id+"/value") == nil ||
			presentedNode(h, id+"/option") != nil || h.Find(id).Value != "Apple" {
			t.Fatalf("value override: value calls %d, option calls %d (was %d)", valueCalls, optionCalls, before)
		}
		beforeValue := valueCalls
		for _, key := range []string{"", "Missing"} {
			update(h, v, func() { selectedKey = key })
			if valueCalls != beforeValue || optionCalls != before || h.Find(id).Value != "" {
				t.Fatalf("unmatched key %q built content: value calls %d, option calls %d", key, valueCalls, optionCalls)
			}
		}
		noErrors(t, h)
	})
}

func TestSearchableSelectOptionContent(t *testing.T) {
	inModes(t, func(t *testing.T, headless func(*testing.T, View) *Headless) {
		options := []string{"Apple", "Blackberry", "Cherry"}
		selected := 1
		states := make(map[int]OptionState)
		v := newView(func(*Cx) Element {
			return Div().Column().Child(SelectStrings("fruit", options).SelectedKey(options[selected]).
				Width(180).Searchable().ValueContent(func(*Cx, []string) Element { return Text("Custom value") }).
				OptionContent(func(_ *Cx, item string, state OptionState) Element {
					i := slices.Index(options, item)
					states[i] = state
					return Text("Option " + strconv.Itoa(i))
				}).
				OnSelect(func(_ *Cx, _ string, item string) { selected = slices.Index(options, item) }))
		})
		h := headless(t, v)
		h.Focus("fruit")
		pressKeys(t, h, "enter")
		clear(states)
		h.Type("ER")
		if opts := h.Find("fruit/options"); opts == nil || len(opts.Children) != 2 || opts.Children[0].Label != "Blackberry" {
			t.Fatalf("search showed unexpected options: %+v", opts)
		}
		if len(states) != 2 || states[1] != (OptionState{Selected: true, Highlighted: true, Query: "ER"}) || states[2] != (OptionState{Query: "ER"}) {
			t.Fatalf("filtered options and their states = %v", states)
		}
		pressKeys(t, h, "down")
		if states[1] != (OptionState{Selected: true, Query: "ER"}) || states[2] != (OptionState{Highlighted: true, Query: "ER"}) || selected != 1 {
			t.Fatalf("after down: selected %d, states %v", selected, states)
		}
		pressKeys(t, h, "enter")
		if selected != 2 || h.Find("fruit").Value != "Cherry" {
			t.Fatalf("enter selected %d, value %q", selected, h.Find("fruit").Value)
		}
		noErrors(t, h)
	})
}

func TestSelectOptionContentRejectsInput(t *testing.T) {
	for _, slot := range []string{"option", "value"} {
		t.Run(slot, func(t *testing.T) {
			invalid := false
			v := newView(func(*Cx) Element {
				s := SelectStrings("fruit", []string{"Apple"}).SelectedKey("Apple")
				content := func(*Cx, string, OptionState) Element { return Button("input", "Invalid") }
				if slot == "option" {
					s.OptionContent(content).ValueContent(func(*Cx, []string) Element { return Text("Apple") })
				} else if invalid {
					s.ValueContent(func(*Cx, []string) Element { return Button("input", "Invalid") })
				}
				return Div().ID("root").Column().Child(s)
			})
			h := headless(t, v)
			h.Focus("root/fruit")
			before := presentedNode(h, "root")
			if slot == "option" {
				pressKeys(t, h, "enter")
			} else {
				update(h, v, func() { invalid = true })
			}
			errs := h.Errors()
			if len(errs) == 0 || !strings.Contains(errs[len(errs)-1].Error(), "which takes input") ||
				presentedNode(h, "root") != before {
				t.Fatalf("build with interactive content did not preserve the frame: %v", errs)
			}
		})
	}
}

// texts returns the labels of the text nodes under n.
func texts(n *SemNode) []string {
	var out []string
	n.Walk(func(c *SemNode) {
		if c.Role == string(RoleText) {
			out = append(out, c.Label)
		}
	})
	return out
}

func TestSelectSearchable(t *testing.T) { inModes(t, testSelectSearchable) }

func TestSelectSearchableTabOrder(t *testing.T) {
	inModes(t, func(t *testing.T, headless func(*testing.T, View) *Headless) {
		for _, tc := range []struct {
			position int
			next     string
			previous string
		}{
			{0, "a", "b"},
			{1, "b", "a"},
			{2, "a", "b"},
		} {
			changes := 0
			h := headless(t, newView(func(*Cx) Element {
				items := []Element{Button("a", "A"), Button("b", "B")}
				pick := SelectStrings("pick", fruits).SelectedKey(fruits[0]).Searchable().OnSelect(func(*Cx, string, string) { changes++ })
				return Column(slices.Insert(items, tc.position, Element(pick))...)
			}))
			for _, query := range []string{"er", "zzz"} {
				for key, want := range map[string]string{"tab": tc.next, "shift-tab": tc.previous} {
					h.Focus("pick")
					must(t, h.Press("enter"))
					h.Type(query)
					if h.Focused() != "pick/search" {
						t.Fatal("search did not take focus")
					}
					must(t, h.Press(key))
					if got := h.Focused(); got != want || h.Find("pick/search") != nil || changes != 0 {
						t.Fatalf("position %d, query %q, %s: focus %q, want %q, changes %d", tc.position, query, key, got, want, changes)
					}
				}
			}
			noErrors(t, h)
		}
	})
}

func testSelectSearchable(t *testing.T, headless func(*testing.T, View) *Headless) {
	v := &selectView{searchable: true}
	h := headless(t, v)
	open := func(click bool) {
		t.Helper()
		if click {
			must(t, h.Click("root/fruit"))
		} else {
			h.Focus("root/fruit")
			must(t, h.Press("enter"))
		}
		if n := h.Find("root/fruit"); n.Expanded == nil || !*n.Expanded || h.Focused() != "root/fruit/search" {
			t.Fatalf("open: %+v, focus %q", n, h.Focused())
		}
	}
	closed := func(focus string) {
		t.Helper()
		if n := h.Find("root/fruit"); (n.Expanded != nil && *n.Expanded) || h.Find("root/fruit/search") != nil || h.Focused() != focus {
			t.Fatalf("not closed: %+v, focus %q, want %q", n, h.Focused(), focus)
		}
	}
	shown := func() []string {
		opts := h.Find("root/fruit/options")
		if opts == nil {
			return nil
		}
		var labels []string
		for _, c := range opts.Children {
			if c.Role == string(RoleOption) {
				labels = append(labels, c.Label)
			}
		}
		return labels
	}

	// Typing filters to the options containing the text; Down and Enter
	// choose among them and focus returns to the trigger.
	open(false)
	if got := shown(); len(got) != len(fruits) {
		t.Fatalf("all options: %v", got)
	}
	h.Type("ER")
	if got := shown(); !slices.Equal(got, []string{"Blueberry", "Cherry"}) {
		t.Fatalf("filtered %v", got)
	}
	if got := h.Find("root/fruit/search").Value; got != "ER" {
		t.Fatalf("search value %q", got)
	}
	must(t, h.Press("down"))
	must(t, h.Press("down")) // stays on the last match
	must(t, h.Press("enter"))
	if v.sel != 4 || !slices.Equal(v.changes, []int{4}) {
		t.Fatalf("Enter chose %d, changes %v", v.sel, v.changes)
	}
	closed("root/fruit")

	// Enter right away chooses the first match.
	open(false)
	h.Type("an")
	must(t, h.Press("enter"))
	if v.sel != 2 {
		t.Fatalf("first match: %d", v.sel)
	}
	closed("root/fruit")

	// No matches.
	open(false)
	h.Type("zz")
	if got := shown(); len(got) != 0 || !slices.Contains(texts(h.Tree()), "No matches") {
		t.Fatalf("no matches: %v, texts %v", got, texts(h.Tree()))
	}
	must(t, h.Press("enter")) // nothing to choose
	if v.sel != 2 || h.Focused() != "root/fruit/search" {
		t.Fatalf("Enter without matches: %d, focus %q", v.sel, h.Focused())
	}

	// Escape closes without choosing; the search text is gone next time.
	must(t, h.Press("escape"))
	closed("root/fruit")
	open(true)
	if got := shown(); len(got) != len(fruits) || h.Find("root/fruit/search").Value != "" {
		t.Fatalf("reopened: %v, search %q", got, h.Find("root/fruit/search").Value)
	}

	// A click on an option chooses it.
	must(t, h.Click(h.Find("root/fruit/options").Children[1].ID))
	if v.sel != 1 {
		t.Fatalf("click chose %d", v.sel)
	}
	closed("root/fruit")

	// Tab closes the list and moves on from the select.
	open(false)
	must(t, h.Press("tab"))
	closed("root/after")
	if v.sel != 1 {
		t.Fatalf("Tab chose %d", v.sel)
	}

	// While closed, letters still select directly.
	h.Focus("root/fruit")
	must(t, h.Press("c"))
	if v.sel != 4 || h.Find("root/fruit/search") != nil {
		t.Fatalf("closed typeahead: %d", v.sel)
	}

	// Agent set_value chooses an option and closes the list.
	open(false)
	c, rev := agentHello(t, h, agent.CapMutate)
	if _, err := c.Act(agent.ActParams{Rev: rev, Target: "root/fruit", Op: agent.OpSetValue, Value: json.RawMessage(`"Apricot"`)}); err != nil || v.sel != 1 {
		t.Fatalf("Agent set_value: %v, selected %d", err, v.sel)
	}
	if n := h.Find("root/fruit"); n.Expanded != nil && *n.Expanded {
		t.Fatal("set_value left the list open")
	}
	noErrors(t, h)
}

type comboView struct {
	value     string
	readOnly  bool
	log       []string
	submitted int
}

// suggestions are the fruits containing the text.
func (v *comboView) suggestions() []string {
	var out []string
	for _, f := range fruits {
		if strings.Contains(strings.ToLower(f), strings.ToLower(strings.TrimSpace(v.value))) {
			out = append(out, f)
		}
	}
	return out
}

func (v *comboView) Render(cx *Cx) Element {
	return Div().ID("root").Column().Child(
		Combobox("fruit", v.value, v.suggestions()).Label("Fruit").Placeholder("Fruit").ReadOnly(v.readOnly).
			OnChange(func(cx *Cx, s string) { v.value = s; v.log = append(v.log, "change "+s) }).
			OnSelect(func(cx *Cx, i int) { v.log = append(v.log, "select "+strconv.Itoa(i)) }).
			OnSubmit(func(cx *Cx) { v.submitted++ }),
		Button("after", "After"),
	)
}

func TestCombobox(t *testing.T) { inModes(t, testCombobox) }

func testCombobox(t *testing.T, headless func(*testing.T, View) *Headless) {
	v := &comboView{}
	h := headless(t, v)
	expanded := func() bool {
		n := h.Find("root/fruit")
		return n.Expanded != nil && *n.Expanded
	}
	active := func() int {
		for i := range fruits {
			if n := h.Find("root/fruit/suggestions/" + strconv.Itoa(i)); n != nil && n.Selected {
				return i
			}
		}
		return -1
	}

	// Focus alone does not open the list.
	h.Focus("root/fruit")
	if expanded() || h.Find("root/fruit/suggestions") != nil {
		t.Fatal("open on focus")
	}
	n := h.Find("root/fruit")
	if n.Role != string(RoleComboBox) || !slices.Equal(n.Options, fruits) || !slices.Contains(n.Actions, agent.OpSetValue) {
		t.Fatalf("combobox %+v", n)
	}
	if ax := findAX(presentAX(t, h), "root/fruit"); ax == nil || ax.Role != "combobox" || !ax.Editable {
		t.Fatalf("accessibility %+v", ax)
	}

	// Typing opens it with the app's suggestions; Down and Up move the
	// highlight; Enter accepts it.
	h.Type("rr")
	if !expanded() || h.Find("root/fruit/suggestions") == nil || h.Find("root/fruit").Value != "rr" ||
		!slices.Equal(h.Find("root/fruit").Options, []string{"Blueberry", "Cherry"}) || active() != -1 {
		t.Fatalf("typed: %+v", h.Find("root/fruit"))
	}
	must(t, h.Press("down"))
	must(t, h.Press("down"))
	must(t, h.Press("down")) // stays on the last
	must(t, h.Press("up"))
	if active() != 0 {
		t.Fatalf("highlighted %d", active())
	}
	v.log = nil
	must(t, h.Press("enter"))
	if v.value != "Blueberry" || !slices.Equal(v.log, []string{"change Blueberry", "select 0"}) || v.submitted != 0 ||
		expanded() || h.Focused() != "root/fruit" {
		t.Fatalf("Enter: %q, log %v, submitted %d", v.value, v.log, v.submitted)
	}

	// Down opens the list without typing; a click accepts and keeps focus.
	must(t, h.Press("down"))
	if !expanded() || active() != 0 {
		t.Fatalf("Down: expanded %v, highlighted %d", expanded(), active())
	}
	h.Type("x") // "Blueberryx": no suggestions, no list
	if expanded() || h.Find("root/fruit/suggestions") != nil {
		t.Fatal("open without suggestions")
	}
	must(t, h.Press("backspace"))
	must(t, h.Press("backspace"))
	must(t, h.Press("backspace"))
	must(t, h.Press("backspace")) // "Bluebe": Blueberry
	v.log = nil
	must(t, h.Click("root/fruit/suggestions/0"))
	if v.value != "Blueberry" || !slices.Equal(v.log, []string{"change Blueberry", "select 0"}) || h.Focused() != "root/fruit" || expanded() {
		t.Fatalf("click: %q, log %v, focus %q", v.value, v.log, h.Focused())
	}

	// Escape closes the list and keeps the text; Enter without a
	// highlight submits.
	h.Type("!")
	must(t, h.Press("backspace"))
	if !expanded() {
		t.Fatal("not open after editing")
	}
	must(t, h.Press("escape"))
	if expanded() || v.value != "Blueberry" || h.Focused() != "root/fruit" {
		t.Fatalf("Escape: %q, focus %q", v.value, h.Focused())
	}
	must(t, h.Press("escape")) // closed: blurs, as in any field, and the text stays
	if v.value != "Blueberry" || h.Focused() != "" {
		t.Fatalf("second Escape: %q, focus %q", v.value, h.Focused())
	}
	h.Focus("root/fruit")
	h.Type("!")
	must(t, h.Press("backspace"))
	v.log = nil
	must(t, h.Press("enter"))
	if v.submitted != 1 || len(v.log) != 0 || expanded() {
		t.Fatalf("submit: %d, log %v", v.submitted, v.log)
	}

	// Leaving the field closes the list.
	must(t, h.Press("down"))
	must(t, h.Press("tab"))
	if h.Focused() != "root/after" || expanded() || h.Find("root/fruit/suggestions") != nil {
		t.Fatalf("Tab: focus %q", h.Focused())
	}

	// Agent set_value takes any text and selects the suggestion equal to it.
	c, rev := agentHello(t, h, agent.CapMutate)
	set := func(text string, log ...string) {
		t.Helper()
		v.log = nil
		if _, err := c.Act(agent.ActParams{Rev: rev, Target: "root/fruit", Op: agent.OpSetValue, Value: json.RawMessage(strconv.Quote(text))}); err != nil {
			t.Fatal(err)
		}
		rev = h.Rev()
		if v.value != text || !slices.Equal(v.log, log) || expanded() {
			t.Fatalf("set_value %q: %q, log %v, expanded %v", text, v.value, v.log, expanded())
		}
	}
	set("e", "change e") // suggestions: Apple, Blueberry, Cherry
	set("Cherry", "change Cherry", "select 2")
	noErrors(t, h)
}

func TestComboboxAndSearchFieldSuggestionContent(t *testing.T) {
	inModes(t, func(t *testing.T, headless func(*testing.T, View) *Headless) {
		for _, field := range []string{"Combobox", "SearchField"} {
			t.Run(field, func(t *testing.T) {
				var value, submitted string
				picked := -1
				invalid := false
				options := []string{"Alpha", "Beta"}
				var states [2]OptionState
				content := func(_ *Cx, index int, state OptionState) Element {
					states[index] = state
					if invalid {
						return Button("input", "Invalid")
					}
					return Column(Text("Custom " + strconv.Itoa(index)).ID("custom")).Height(38)
				}
				v := newView(func(*Cx) Element {
					var input Element
					if field == "SearchField" {
						input = SearchField("field", value).OnChange(func(_ *Cx, s string) { value = s }).Suggestions(options).SuggestionContent(content).
							OnSubmit(func(*Cx) { submitted = value })
					} else {
						input = Combobox("field", value, options).OnChange(func(_ *Cx, s string) { value = s }).SuggestionContent(content).
							OnSelect(func(_ *Cx, i int) { picked = i })
					}
					return Div().ID("root").Column().Child(input)
				})
				h := headless(t, v)
				const id = "root/field"
				h.Focus(id)
				h.Type("a")
				if states != ([2]OptionState{}) {
					t.Fatalf("typing highlighted a suggestion: %+v", states)
				}
				for i, option := range options {
					row := id + "/suggestions/" + strconv.Itoa(i)
					if n := h.Find(row); n == nil || n.Label != option || len(n.Children) != 0 {
						t.Fatalf("suggestion %d semantics = %+v, want label %q without children", i, n, option)
					}
					if n := presentedNode(h, row); n.bounds.Height != 38 || presentedNode(h, row+"/custom") == nil {
						t.Fatalf("suggestion %d did not use the taller custom content: bounds %v", i, n.bounds)
					}
				}
				pressKeys(t, h, "down")
				if states != ([2]OptionState{{Highlighted: true}, {}}) {
					t.Fatalf("first Down: states %+v", states)
				}
				pressKeys(t, h, "down")
				if states != ([2]OptionState{{}, {Highlighted: true}}) {
					t.Fatalf("second Down: states %+v", states)
				}
				pressKeys(t, h, "enter")
				if value != "Beta" || h.Find(id).Value != "Beta" || h.Find(id+"/suggestions") != nil {
					t.Fatalf("accepting suggestion: value %q, control %+v", value, h.Find(id))
				}
				if field == "SearchField" && submitted != "Beta" || field == "Combobox" && picked != 1 {
					t.Fatalf("accepted suggestion: index %d, submitted %q", picked, submitted)
				}
				noErrors(t, h)

				update(h, v, func() { invalid = true })
				before := presentedNode(h, "root")
				pressKeys(t, h, "down")
				errs := h.Errors()
				if len(errs) == 0 || !strings.Contains(errs[len(errs)-1].Error(), "which takes input") ||
					presentedNode(h, "root") != before {
					t.Fatalf("suggestion with input did not preserve the frame: %v", errs)
				}
			})
		}
	})
}

func TestComboboxReadOnly(t *testing.T) { inModes(t, testComboboxReadOnly) }

func testComboboxReadOnly(t *testing.T, headless func(*testing.T, View) *Headless) {
	v := &comboView{value: "a", readOnly: true}
	h := headless(t, v)
	h.Focus("root/fruit")
	must(t, h.Press("down"))
	if n := h.Find("root/fruit"); (n.Expanded != nil && *n.Expanded) || h.Find("root/fruit/suggestions") != nil ||
		slices.Contains(n.Actions, agent.OpSetValue) || !n.ReadOnly {
		t.Fatalf("read-only %+v", n)
	}
	noErrors(t, h)
}

func TestListTypeahead(t *testing.T) {
	inModesWith(t, HeadlessOptions{ManualClock: true}, testListTypeahead)
}

func testListTypeahead(t *testing.T, headless func(*testing.T, View) *Headless) {
	type file struct{ name, kind string }
	files := []file{{"alpha.go", "Go"}, {"beta.md", "Markdown"}, {"bravo.go", "Go"}, {"charlie.txt", "Text"}}
	model := Slice(files, func(f file) string { return f.name })
	list, table := -1, -1
	v := newView(func(cx *Cx) Element {
		return Div().ID("root").Column().Child(
			List("files", model, func(cx *Cx, f file, i int) Element { return Text(f.name) }).
				Selected(list).OnSelect(func(cx *Cx, i int) { list = i }).
				Typeahead(func(f file) string { return f.name }).Height(100),
			Table("table", model, Col("icon", "", func(cx *Cx, f file, i int) Element { return Text("·") }),
				TextCol("name", "Name", func(f file) string { return f.name }),
				TextCol("kind", "Kind", func(f file) string { return f.kind })).
				Selected(table).OnSelect(func(cx *Cx, i int) { table = i }).Height(150),
		)
	})
	h := headless(t, v)
	h.Focus("root/files")
	for _, s := range []struct {
		key  string
		want int
	}{{"b", 1}, {"b", 2}, {"c", 3}, {"down", 3}, {"up", 2}} {
		h.Advance(2 * time.Second)
		must(t, h.Press(s.key))
		if list != s.want {
			t.Fatalf("list after %q: %d, want %d", s.key, list, s.want)
		}
	}
	// A table matches its first text column.
	focus := ""
	for _, id := range nodeIDs(h.w.presented.focusOrder()) {
		if strings.HasPrefix(id, "root/table") {
			focus = id
			break
		}
	}
	h.Focus(focus)
	must(t, h.Press("c"))
	if table != 3 {
		t.Fatalf("table typeahead (focus %q): %d", focus, table)
	}
	noErrors(t, h)
}

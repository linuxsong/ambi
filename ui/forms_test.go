package ui

import (
	"encoding/json"
	"slices"
	"testing"

	"github.com/linuxsong/ambi/agent"
	"github.com/linuxsong/ambi/internal/platform"
)

// presentAX builds the presented frame's accessibility tree.
func presentAX(t *testing.T, h *Headless) *platform.AXNode {
	t.Helper()
	p := &axWindow{}
	h.do(func() {
		w := h.w
		w.plat, w.surface = p, &countingSurface{}
		defer func() { w.plat, w.surface, w.needsFrame = nil, nil, false }()
		w.invalidate(w.root)
		w.produceFrame(true)
	})
	if len(p.trees) == 0 {
		t.Fatal("no accessibility tree")
	}
	return p.trees[len(p.trees)-1]
}

func findAX(n *platform.AXNode, id string) *platform.AXNode {
	if n == nil || n.ID == id {
		return n
	}
	for _, c := range n.Children {
		if f := findAX(c, id); f != nil {
			return f
		}
	}
	return nil
}

// A mixed checkbox reports mixed, draws a dash and becomes checked when
// toggled.
func TestCheckboxMixed(t *testing.T) {
	all, some := false, true
	v := newView(func(cx *Cx) Element {
		return Div().ID("root").Column().Child(
			Checkbox("all", all).Mixed(some && !all).Text("All").OnToggle(func(cx *Cx, c bool) { all, some = c, c }),
			Checkbox("sw", false).Switch().Mixed(true).Text("Switch"),
		)
	})
	h := headless(t, v)
	n := h.Find("root/all")
	if n.Checked == nil || *n.Checked || !n.Mixed || n.Role != "checkbox" {
		t.Fatalf("mixed checkbox %+v", n)
	}
	if ax := findAX(presentAX(t, h), "root/all"); ax == nil || ax.Checked != 2 {
		t.Fatalf("accessibility checked %+v", ax)
	}
	if sw := h.Find("root/sw"); sw.Mixed {
		t.Fatal("a switch has no mixed state")
	}
	if err := h.Click("root/all"); err != nil {
		t.Fatal(err)
	}
	if n := h.Find("root/all"); !all || n.Mixed || n.Checked == nil || !*n.Checked {
		t.Fatalf("after toggling: all %v, %+v", all, n)
	}
}

type radioGroupView struct {
	sel      int // -1 none
	disabled int // -1 none
	log      []int
}

func (v *radioGroupView) Render(cx *Cx) Element {
	g := RadioGroup("size", v.sel).Label("Size").OnSelect(func(cx *Cx, sel int) {
		v.sel = sel
		v.log = append(v.log, sel)
	})
	for i, s := range []string{"S", "M", "L", "XL"} {
		g.Child(Radio(s, i).Text(s).Disabled(v.disabled == i))
	}
	return Div().ID("root").Column().Child(
		Button("before", "Before"),
		g,
		Button("after", "After"),
	)
}

func TestRadioGroupKeys(t *testing.T) {
	v := &radioGroupView{sel: 2, disabled: -1}
	h := headless(t, v)
	if n := h.Find("root/size"); n.Role != "radiogroup" || n.Label != "Size" || len(n.Children) != 4 {
		t.Fatalf("radio group %+v", n)
	}
	if ax := findAX(presentAX(t, h), "root/size"); ax == nil || ax.Role != "radiogroup" {
		t.Fatalf("accessibility radio group %+v", ax)
	}
	// The group is one Tab stop, its selected radio.
	h.Focus("root/before")
	h.Press("tab")
	if f := h.Focused(); f != "root/size/L" {
		t.Fatalf("Tab into the group: %q", f)
	}
	h.Press("tab")
	if f := h.Focused(); f != "root/after" {
		t.Fatalf("Tab out of the group: %q", f)
	}
	h.Press("shift-tab")
	if f := h.Focused(); f != "root/size/L" {
		t.Fatalf("Shift-Tab into the group: %q", f)
	}
	// Arrows move and select, wrapping.
	for _, c := range []struct {
		key  string
		want int
	}{{"down", 3}, {"right", 0}, {"up", 3}, {"left", 2}} {
		h.Press(c.key)
		if want := "root/size/" + []string{"S", "M", "L", "XL"}[c.want]; h.Focused() != want || v.sel != c.want {
			t.Fatalf("%s: focus %q, selected %d; want %q", c.key, h.Focused(), v.sel, want)
		}
	}
	noErrors(t, h)
}

func TestRadioGroupStopAndDisabled(t *testing.T) {
	// Nothing selected: the first enabled radio is the stop.
	v := &radioGroupView{sel: -1, disabled: 0}
	h := headless(t, v)
	h.Focus("root/before")
	h.Press("tab")
	if f := h.Focused(); f != "root/size/M" {
		t.Fatalf("Tab into a group without a selection: %q", f)
	}
	// Arrows skip the disabled radio.
	h.Press("up")
	h.Press("down")
	if f := h.Focused(); f != "root/size/M" || !slices.Equal(v.log, []int{3, 1}) {
		t.Fatalf("arrows around the disabled radio: focus %q, selections %v", f, v.log)
	}
}

type fieldView struct {
	email, notes string
	err          string
	agree        bool
	size         int
}

func (v *fieldView) Render(cx *Cx) Element {
	return Div().ID("root").Column().Gap(12).Child(
		Field("Email", TextField("email", v.email).OnChange(func(_ *Cx, s string) { v.email = s }).Placeholder("name@example.com")).
			Required().Description("Used to sign in").Error(v.err),
		Field("Notes", TextArea("notes", v.notes).OnChange(func(_ *Cx, s string) { v.notes = s })).Description("Optional"),
		Field("Terms", Checkbox("agree", v.agree).Text("I agree")),
		Field("Size", RadioGroup("size", v.size).
			OnSelect(func(cx *Cx, size int) { v.size = size }).
			Child(
				Radio("s", 0).Text("S"),
				Radio("m", 1).Text("M"),
			)),
	)
}

func TestFieldSemantics(t *testing.T) {
	v := &fieldView{size: 1}
	h := headless(t, v)
	n := h.Find("root/email")
	if n.Label != "Email" || n.Placeholder != "name@example.com" || n.Description != "Used to sign in" || !n.Required || n.Invalid {
		t.Fatalf("email %+v", n)
	}
	if n := h.Find("root/notes"); n.Label != "Notes" || n.Description != "Optional" || n.Required {
		t.Fatalf("notes %+v", n)
	}
	// The checkbox keeps its own name.
	if n := h.Find("root/agree"); n.Label != "I agree" {
		t.Fatalf("checkbox %+v", n)
	}
	if n := h.Find("root/size"); n.Label != "Size" || n.Role != "radiogroup" {
		t.Fatalf("radio group %+v", n)
	}
	// The field's texts are not nodes of their own.
	var texts []string
	var walk func(*SemNode)
	walk = func(n *SemNode) {
		if n.Role == "text" {
			texts = append(texts, n.Label)
		}
		for _, c := range n.Children {
			walk(c)
		}
	}
	walk(h.Tree())
	if len(texts) > 0 {
		t.Fatalf("field texts in the tree: %q", texts)
	}
	ax := findAX(presentAX(t, h), "root/email")
	if ax == nil || !ax.Required || ax.Placeholder != "name@example.com" || ax.Description != "Used to sign in" {
		t.Fatalf("accessibility %+v", ax)
	}

	v.err = "Not an email address"
	h.do(func() { h.w.invalidate(h.w.root) })
	h.Settle()
	if n := h.Find("root/email"); !n.Invalid || n.Description != v.err {
		t.Fatalf("invalid email %+v", n)
	}
	noErrors(t, h)
}

func TestFieldLabelFocusesControl(t *testing.T) {
	v := &fieldView{size: 1}
	h := headless(t, v)
	labelAt := func(id string) (float32, float32) {
		b := h.Find(id).Bounds
		return b[0] + 4, b[1] - 8 // the label is just above the control
	}
	for _, c := range []struct{ control, want string }{
		{"root/email", "root/email"},
		{"root/notes", "root/notes"},
		{"root/size", "root/size/m"}, // the group's selected radio
	} {
		h.Focus("")
		x, y := labelAt(c.control)
		h.ClickAt(x, y)
		if f := h.Focused(); f != c.want {
			t.Errorf("click on the %s label: focus %q, want %q", c.control, f, c.want)
		}
	}
	// A click on the description does not.
	h.Focus("")
	b := h.Find("root/email").Bounds
	h.ClickAt(b[0]+4, b[1]+b[3]+8)
	if f := h.Focused(); f != "" {
		t.Errorf("click on the description: focus %q", f)
	}
}

func TestFieldWithThemeControl(t *testing.T) {
	inModes(t, func(t *testing.T, headless func(*testing.T, View) *Headless) {
		var outer, inner int
		errText := "Invalid email"
		v := newView(func(*Cx) Element {
			return Div().ID("root").Column().Child(
				Field("Email", WithTheme(DarkTheme(), func(*Cx) Element {
					outer++
					return WithTheme(nil, func(cx *Cx) Element {
						inner++
						if cx.Theme().Surface != DarkTheme().Surface {
							t.Error("lost the enclosing theme")
						}
						return TextField("email", "").Placeholder("name@example.com")
					})
				})).Required().Description("Contact address").Error(errText),
				Field("Agreement", WithTheme(nil, func(*Cx) Element {
					return Checkbox("agree", false).Text("I agree")
				})).Required(),
			)
		})
		h := headless(t, v)
		n := h.Find("root/email")
		if n == nil || n.Label != "Email" || !n.Required || !n.Invalid || n.Description != errText {
			t.Fatalf("themed field: %+v", n)
		}
		if outer != 1 || inner != 1 {
			t.Fatalf("theme builds = %d/%d, want one per scope", outer, inner)
		}
		if c := h.Find("root/agree"); c == nil || c.Label != "I agree" || !c.Required {
			t.Fatalf("themed checkbox: %+v", c)
		}
		h.ClickAt(n.Bounds[0]+4, n.Bounds[1]-8)
		if h.Focused() != "root/email" {
			t.Fatalf("label focused %q", h.Focused())
		}
		update(h, v, func() { errText = "" })
		if next := h.Find("root/email"); next.Invalid || next.Description != "Contact address" || !next.Required || !n.Invalid {
			t.Fatalf("updated field: %+v, previous field: %+v", next, n)
		}
		noErrors(t, h)
	})
}

func TestFieldRef(t *testing.T) {
	v := newView(func(cx *Cx) Element {
		return Div().ID("root").Child(Field("Name", TextField("name", "")).Ref(&Ref{}))
	})
	h := headless(t, v)
	if errs := h.Errors(); len(errs) == 0 {
		t.Fatal("a Ref on a Field is not reported")
	}
}

// The field's own layout setters win over its default column.
func TestFieldLayoutSetters(t *testing.T) {
	var s string
	bounds := func(field func(*FieldElement) *FieldElement) [4]float32 {
		v := newView(func(cx *Cx) Element {
			return Div().ID("root").Child(field(Field("Label", TextField("t", s).OnChange(func(_ *Cx, val string) { s = val }))))
		})
		return headless(t, v).Find("root/t").Bounds
	}
	base := bounds(func(f *FieldElement) *FieldElement { return f })
	if gap := bounds(func(f *FieldElement) *FieldElement { return f.Gap(40) }); gap[1] != base[1]+36 {
		t.Errorf("Gap(40): control at %v, by default at %v", gap, base)
	}
	if row := bounds(func(f *FieldElement) *FieldElement { return f.Row() }); row[0] <= base[0] || row[1] >= base[1] {
		t.Errorf("Row: control at %v, by default at %v", row, base)
	}
}

type readOnlyView struct {
	value, text string
	keys        []string
}

func (v *readOnlyView) Render(cx *Cx) Element {
	return Div().ID("root").Column().OnKeyDown(func(cx *Cx, e KeyEvent) bool {
		v.keys = append(v.keys, string(e.Key))
		return false
	}).Child(
		TextField("f", v.value).OnChange(func(_ *Cx, s string) { v.value = s }).ReadOnly(true).Placeholder("Value"),
		TextArea("a", v.text).OnChange(func(_ *Cx, s string) { v.text = s }).ReadOnly(true),
	)
}

func TestTextFieldReadOnly(t *testing.T) {
	v := &readOnlyView{value: "hello", text: "line"}
	h := headless(t, v)
	fw := &fakeWindow{}
	h.do(func() { h.w.plat = fw })
	n := h.Find("root/f")
	if !n.ReadOnly || n.Label != "Value" || n.Placeholder != "" || slices.Contains(n.Actions, agent.OpSetValue) {
		t.Fatalf("read-only field %+v", n)
	}
	if err := h.Click("root/f"); err != nil {
		t.Fatal(err)
	}
	if h.Focused() != "root/f" {
		t.Fatalf("focus %q", h.Focused())
	}
	if ti := fw.last(); ti != nil {
		t.Fatalf("a read-only field gets text input %+v", ti)
	}
	h.Press("end")
	h.Type("x")
	if v.value != "hello" {
		t.Fatalf("typing changed the value to %q", v.value)
	}
	h.Run(func(app *App) { _ = app.WriteClipboard(TextPackage("pasted")) })
	for _, k := range []string{"backspace", "home", "delete", "mod-a", "mod-x", "mod-v"} {
		h.Press(k)
		if v.value != "hello" {
			t.Fatalf("%s changed the value to %q", k, v.value)
		}
	}
	if !slices.Contains(v.keys, "backspace") {
		t.Fatalf("edit keys do not reach OnKeyDown: %v", v.keys)
	}
	// Selecting and copying work.
	h.Press("mod-a")
	h.Press("mod-c")
	if got := h.Clipboard(); got != "hello" {
		t.Fatalf("copied %q", got)
	}
	// Enter in a read-only text area adds no line.
	h.Focus("root/a")
	h.Press("end")
	h.Press("enter")
	if v.text != "line" {
		t.Fatalf("text area changed to %q", v.text)
	}

	c, rev := agentHello(t, h, agent.CapMutate)
	val, _ := json.Marshal("changed")
	_, err := c.Act(agent.ActParams{Rev: rev, Target: "root/f", Op: agent.OpSetValue, Value: val})
	if agent.ErrorCode(err) != agent.ErrBadRequest || v.value != "hello" {
		t.Fatalf("set_value on a read-only field: %v, %q", err, v.value)
	}
}

// The placeholder is the label of a field without one, and is redacted in
// private fields.
func TestPlaceholderSemantics(t *testing.T) {
	v := newView(func(cx *Cx) Element {
		return Div().ID("root").Column().Child(
			TextField("a", "").Placeholder("Search"),
			TextField("b", "").Label("Query").Placeholder("Search"),
			TextField("c", "").Label("Token").Placeholder("abc-123").Private(),
		)
	})
	h := headless(t, v)
	if n := h.Find("root/a"); n.Label != "Search" || n.Placeholder != "" {
		t.Fatalf("placeholder as label %+v", n)
	}
	if n := h.Find("root/b"); n.Label != "Query" || n.Placeholder != "Search" {
		t.Fatalf("placeholder %+v", n)
	}
	c, _ := agentHello(t, h, agent.CapMutate)
	obs, err := c.Observe(agent.ObserveParams{Root: "root/c"})
	if err != nil {
		t.Fatal(err)
	}
	if obs.Tree.Placeholder != "" || !obs.Tree.Private {
		t.Fatalf("private placeholder %+v", obs.Tree)
	}
}

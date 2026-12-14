package ui_test

import (
	"fmt"

	"github.com/linuxsong/ambi/agent"
	"github.com/linuxsong/ambi/ui"
)

// Counter is the smallest view: state in fields, UI in Render.
type Counter struct{ count int }

func (c *Counter) Render(cx *ui.Cx) ui.Element {
	return ui.Div().Column().Gap(12).Padding(24).AlignItems(ui.Center).
		Child(ui.Text(fmt.Sprintf("Count: %d", c.count)).ID("label")).
		Child(ui.Button("inc", "Increment").Primary().OnClick(func(cx *ui.Cx) { c.count++ }))
}

// Test a view without a display: clicks go through real hit testing.
func ExampleNewHeadless() {
	w := ui.NewHeadless(&Counter{}, ui.HeadlessOptions{Width: 320, Height: 200})
	defer w.Close()
	w.Click("inc")
	w.Click("inc")
	fmt.Println(w.Find("label").Label)
	// Output: Count: 2
}

var AddItem = ui.NewAction("example.add", ui.Mutate)

// Shopping uses a named action shared by a button, Enter in the field,
// key bindings and Agents.
type Shopping struct {
	items []string
	draft string
}

func (s *Shopping) Render(cx *ui.Cx) ui.Element {
	list := ui.Div().ID("items").Column()
	for i, it := range s.items {
		list.Child(ui.Text(it).ID(fmt.Sprint(i)))
	}
	return ui.Div().ID("shop").Column().Gap(8).Padding(16).
		On(AddItem.Handle(func(cx *ui.Cx) error {
			if s.draft != "" {
				s.items = append(s.items, s.draft)
				s.draft = ""
			}
			return nil
		})).
		Child(ui.Div().Row().Gap(8).
			Child(ui.TextField("draft", s.draft).OnChange(func(_ *ui.Cx, v string) { s.draft = v }).Placeholder("Item").Grow(1).Action(AddItem)).
			Child(ui.Button("add", "Add").Action(AddItem))).
		Child(list)
}

// Drive the same view through the Agent protocol, as an AI agent would.
func ExampleHeadless_Agent() {
	w := ui.NewHeadless(&Shopping{}, ui.HeadlessOptions{Width: 400, Height: 300})
	defer w.Close()
	c := w.Agent()
	c.Hello(agent.HelloParams{Client: "example", Capabilities: []string{agent.CapMutate}})
	obs, _ := c.Observe(agent.ObserveParams{})
	c.Act(agent.ActParams{Rev: obs.Rev, Target: "shop/draft", Op: agent.OpSetValue, Value: []byte(`"apples"`)})
	c.Invoke(agent.InvokeParams{Action: "example.add", Target: "shop/draft"})
	obs, _ = c.Observe(agent.ObserveParams{Root: "shop/items"})
	for _, n := range obs.Tree.Children {
		fmt.Println(n.Role, n.Label)
	}
	// Output: statictext apples
}

// Greeter renders a controlled text field backed by a view field.
type Greeter struct {
	name     string
	greeting string
}

func (g *Greeter) Render(cx *ui.Cx) ui.Element {
	return ui.Div().ID("greeter").Column().Gap(8).Padding(16).
		Child(ui.TextField("name", g.name).Placeholder("Your name").
			OnChange(func(_ *ui.Cx, s string) { g.name = s }).
			OnSubmit(func(cx *ui.Cx) { g.greeting = "Hello, " + g.name + "!" })).
		Child(ui.Text(g.greeting).ID("greeting"))
}

// A TextField reports committed input through OnChange (or Bind); OnSubmit runs
// on Enter.
func ExampleTextField() {
	g := &Greeter{}
	w := ui.NewHeadless(g, ui.HeadlessOptions{Width: 320, Height: 200})
	defer w.Close()
	w.Click("greeter/name") // focus the field
	w.Type("Ada")
	w.Press("enter")
	fmt.Println(g.name)
	fmt.Println(w.Find("greeter/greeting").Label)
	// Output:
	// Ada
	// Hello, Ada!
}

var (
	Reset = ui.NewAction("example.reset", ui.Mutate)
	SetTo = ui.NewActionOf[int]("example.set", ui.Mutate)
)

// Score handles a plain and a typed action on its root element.
type Score struct{ value int }

func (s *Score) Render(cx *ui.Cx) ui.Element {
	return ui.Div().ID("score").Column().Gap(8).Padding(16).
		On(Reset.Handle(func(cx *ui.Cx) error { s.value = 0; return nil })).
		On(SetTo.Handle(func(cx *ui.Cx, v int) error { s.value = v; return nil })).
		Child(ui.Text(fmt.Sprint(s.value)).ID("value")).
		Child(ui.Button("ten", "Set to 10").Action(SetTo.With(10)))
}

// Actions are triggered the same way by buttons, key bindings, menus and
// Agents; dispatch walks up from the focused (or clicked) element to the
// first handler.
func ExampleNewAction() {
	w := ui.NewHeadless(&Score{}, ui.HeadlessOptions{Width: 320, Height: 200})
	defer w.Close()
	// Key bindings are installed on the App, normally in the setup
	// function passed to ui.Run.
	w.Run(func(app *ui.App) { app.BindKeys(ui.Key("mod-r", Reset)) })

	w.Click("score/ten")
	fmt.Println(w.Find("score/value").Label)
	w.Press("mod-r")
	fmt.Println(w.Find("score/value").Label)
	// Output:
	// 10
	// 0
}

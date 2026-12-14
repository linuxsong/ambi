package ui_test

import (
	"fmt"

	"github.com/linuxsong/ambi/ui"
)

// Section is a reusable collapsible section defined outside package ui.
type Section struct {
	ui.ComponentBase
	ID, Title string
	Body      ui.Element
}

// sectionState is private, so no other component shares its KeyedState.
type sectionState struct{ open bool }

func (s *Section) Build(cx *ui.Cx) ui.Element {
	st := ui.KeyedState[sectionState](cx, s.ID)
	d := ui.Div().ID(s.ID).Column().Gap(4).
		Child(ui.Button("toggle", s.Title).OnClick(func(cx *ui.Cx) { st.open = !st.open }))
	if st.open {
		d.Child(s.Body)
	}
	return d
}

type settings struct{}

func (*settings) Render(cx *ui.Cx) ui.Element {
	return ui.Div().Column().Padding(16).
		Child(&Section{ID: "net", Title: "Network", Body: ui.Text("Proxy: off").ID("body")})
}

// A component keeps its state in KeyedState; the view it appears in
// re-renders after the component's handlers run.
func ExampleComponentBase() {
	w := ui.NewHeadless(&settings{}, ui.HeadlessOptions{Width: 320, Height: 200})
	defer w.Close()
	fmt.Println(w.Find("net/body") != nil)
	w.Click("net/toggle")
	fmt.Println(w.Find("net/body").Label)
	// Output:
	// false
	// Proxy: off
}

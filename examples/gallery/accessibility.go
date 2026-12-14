package main

import (
	"fmt"

	"github.com/linuxsong/ambi/ui"
)

type accessibilityPage struct {
	activations                           int
	checked, expanded                     bool
	volume                                float32
	input, notes, readOnly, password, rtl string
	treeRow                               string
	listSelection                         ui.Selection
}

func newAccessibilityPage() *accessibilityPage {
	return &accessibilityPage{
		checked:  true,
		volume:   40,
		input:    "你🌱z",
		notes:    "First line\nSecond line",
		readOnly: "Read-only sample",
		password: "e\u0301👩‍💻",
		rtl:      "שלום עולם",
		treeRow:  "Branch",
	}
}

func (p *accessibilityPage) Render(_ *ui.Cx) ui.Element {
	list := ui.List("fruit", ui.Slice([]string{"Apple", "Pear"}, func(name string) string { return name }),
		func(_ *ui.Cx, name string, _ int) ui.Element { return ui.Text(name) }).
		Label("Fruit").RowHeight(28).Height(62).Selection(&p.listSelection)
	project := []*treeNode{{name: "Branch", children: []*treeNode{{name: "Leaf"}}}}
	model := ui.TreeOf(project, func(n *treeNode) string { return n.name }, func(n *treeNode) []*treeNode { return n.children })
	tree := ui.Tree("project", model, func(_ *ui.Cx, n *treeNode) ui.Element { return ui.Text(n.name) }).
		Label("Project").RowHeight(28).Height(62).Selected(p.treeRow).
		OnSelect(func(_ *ui.Cx, key string) { p.treeRow = key }).
		Expanded(func(key string) bool { return key == "Branch" && p.expanded }).
		OnExpand(func(_ *ui.Cx, _ string, open bool) { p.expanded = open })
	return ui.Div().ID("accessibility").SizeFull().Column().OverflowYScroll().Padding(24).Gap(12).Child(
		ui.Div().Row().Gap(12).AlignItems(ui.Center).Child(
			ui.Button("activate", "Activate sample").OnClick(func(_ *ui.Cx) { p.activations++ }),
			ui.Button("disabled", "Disabled sample").Disabled(true),
			ui.Text(fmt.Sprintf("Activations: %d", p.activations)).ID("activations"),
		),
		ui.Checkbox("checked", p.checked).Text("Checked sample").OnToggle(func(_ *ui.Cx, checked bool) { p.checked = checked }),
		ui.Slider("volume", p.volume, 0, 100).Label("Volume").OnChange(func(_ *ui.Cx, value float32) { p.volume = value }),
		ui.Field("Text sample", ui.TextField("input", p.input).OnChange(func(_ *ui.Cx, s string) { p.input = s })).Required().Description("Type an example"),
		ui.TextArea("notes", p.notes).OnChange(func(_ *ui.Cx, s string) { p.notes = s }).Label("Multiline sample").Height(78),
		ui.TextField("read-only", p.readOnly).Label("Read-only sample").ReadOnly(true),
		ui.TextField("password", p.password).OnChange(func(_ *ui.Cx, s string) { p.password = s }).Label("Password sample").Secure(),
		ui.TextField("rtl", p.rtl).OnChange(func(_ *ui.Cx, s string) { p.rtl = s }).Label("Right-to-left sample"),
		ui.Div().Row().Gap(12).Child(ui.Div().Column().Grow(1).Child(list), ui.Div().Column().Grow(1).Child(tree)),
	)
}

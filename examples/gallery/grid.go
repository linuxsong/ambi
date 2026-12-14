package main

import (
	"fmt"

	"github.com/linuxsong/ambi/ui"
)

type gridPage struct {
	name   string
	email  string
	notes  string
	status string
	flow   string
}

func newGridPage() *gridPage {
	return &gridPage{
		name:   "Ada Lovelace",
		email:  "ada@example.com",
		notes:  "Labels share column width and align on first text baseline.",
		status: "Edit fields and click Save.",
		flow:   "row",
	}
}

func (p *gridPage) gridAutoFlow() ui.GridAutoFlow {
	switch p.flow {
	case "column":
		return ui.GridAutoFlowColumn
	case "row-dense":
		return ui.GridAutoFlowRowDense
	case "column-dense":
		return ui.GridAutoFlowColumnDense
	default:
		return ui.GridAutoFlowRow
	}
}

func (p *gridPage) Render(cx *ui.Cx) ui.Element {
	th := cx.Theme()
	card := func(title string, children ...ui.Element) *ui.DivElement {
		return ui.Div().Column().Gap(12).Padding(16).Background(th.Surface).Border(1, th.Border).Radius(10).
			Child(ui.Text(title).TextRole(ui.TextRoleHeadline)).Child(children...)
	}
	tile := func(id, label string, c ui.Color) *ui.DivElement {
		return ui.Div().ID(id).Role(ui.RoleGroup).Label(label).Padding(10).Radius(6).Background(c).TextColor(ui.White).
			AlignItems(ui.Center).JustifyContent(ui.Center).
			Child(ui.Text(label))
	}

	formGrid := ui.Grid(
		ui.Text("Name").ID("lbl-name"),
		ui.TextField("name", p.name).Label("Name").OnChange(func(_ *ui.Cx, s string) { p.name = s }),
		ui.Text("Email address").ID("lbl-email"),
		ui.TextField("email", p.email).Label("Email address").OnChange(func(_ *ui.Cx, s string) { p.email = s }),
		ui.Text("Notes").ID("lbl-notes").AlignSelf(ui.Start),
		ui.TextArea("notes", p.notes).Label("Notes").OnChange(func(_ *ui.Cx, s string) { p.notes = s }).Rows(3),
		ui.Row(
			ui.Button("reset", "Reset").OnClick(func(*ui.Cx) {
				p.name, p.email, p.notes, p.status = "", "", "", "Cleared."
			}),
			ui.Button("save", "Save").Primary().OnClick(func(*ui.Cx) {
				p.status = fmt.Sprintf("Saved %s <%s>", p.name, p.email)
			}),
		).ID("actions").Gap(8).GridColumn(1).JustifySelf(ui.End),
	).ID("form").
		GridColumns(ui.TrackMaxContent, ui.TrackFraction(1)).
		GapX(12).GapY(8).
		AlignItems(ui.Baseline)

	spanGrid := ui.Grid(
		tile("header", "Header (span 3)", ui.RGB(0x2f6fde)).GridColumn(0).GridColumnSpan(3),
		tile("sidebar", "Sidebar (row span 2)", ui.RGB(0x1f9d72)).GridColumn(0).GridRow(1).GridRowSpan(2),
		tile("main", "Main (col span 2)", ui.RGB(0xd9822b)).GridColumn(1).GridColumnSpan(2).GridRow(1),
		tile("detail-a", "Detail A", ui.RGB(0x6b5ce7)).GridColumn(1).GridRow(2),
		tile("detail-b", "Detail B", ui.RGB(0xb83280)).GridColumn(2).GridRow(2),
	).ID("spans").
		GridColumnCount(3).
		GridAutoRows(ui.TrackFixed(44)).
		Gap(8)

	autoCards := ui.Grid().ID("cards").
		GridColumns(ui.TrackRepeatAutoFill(ui.TrackMinMax(ui.TrackFixed(130), ui.TrackFraction(1)))).
		GridAutoRows(ui.TrackFixed(52)).
		Gap(8)
	cardColors := []ui.Color{
		ui.RGB(0x2563eb), ui.RGB(0x0d9488), ui.RGB(0xd97706),
		ui.RGB(0x7c3aed), ui.RGB(0xdb2777), ui.RGB(0x475569),
	}
	for i, c := range cardColors {
		autoCards.Child(tile(fmt.Sprintf("card-%d", i), fmt.Sprintf("Card %d", i+1), c))
	}

	flow := p.gridAutoFlow()
	flowGrid := ui.Grid().ID("flow-grid").GridAutoFlow(flow).Gap(8)
	if flow == ui.GridAutoFlowColumn || flow == ui.GridAutoFlowColumnDense {
		flowGrid.GridRows(ui.TrackFixed(36), ui.TrackFixed(36), ui.TrackFixed(36)).
			GridAutoColumns(ui.TrackFixed(110)).
			Child(
				tile("f0", "1 (row 1, span 2)", ui.RGB(0x2f6fde)).GridRow(1).GridRowSpan(2),
				tile("f1", "2 (span 2)", ui.RGB(0x1f9d72)).GridRowSpan(2),
				tile("f2", "3 (auto)", ui.RGB(0xd9822b)),
				tile("f3", "4 (auto)", ui.RGB(0xb83280)),
			)
	} else {
		flowGrid.GridColumnCount(3).
			GridAutoRows(ui.TrackFixed(36)).
			Child(
				tile("f0", "1 (col 1, span 2)", ui.RGB(0x2f6fde)).GridColumn(1).GridColumnSpan(2),
				tile("f1", "2 (span 2)", ui.RGB(0x1f9d72)).GridColumnSpan(2),
				tile("f2", "3 (auto)", ui.RGB(0xd9822b)),
				tile("f3", "4 (auto)", ui.RGB(0xb83280)),
			)
	}

	return ui.Div().ID("grid").Column().Gap(16).
		Child(card("Two-column baseline form",
			formGrid,
			ui.Text(p.status).ID("form-status").TextRole(ui.TextRoleCaption).TextColor(th.TextMuted))).
		Child(card("Explicit placement and spans", spanGrid)).
		Child(card("Responsive auto-fill cards (repeat(auto-fill, minmax(130px, 1fr)))", autoCards)).
		Child(card("Auto-flow (sparse vs dense)",
			ui.Segmented("flow", p.flow).Label("Auto-flow").
				Option("row", "Row").
				Option("row-dense", "Row dense").
				Option("column", "Column").
				Option("column-dense", "Column dense").
				OnSelect(func(_ *ui.Cx, key string) { p.flow = key }),
			flowGrid,
			ui.Text("Dense backfilling changes visual placement while keyboard focus and screen readers keep source order.").
				FontSize(12).TextColor(th.TextMuted)))
}

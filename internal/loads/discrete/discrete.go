// Package discrete is the discrete operation load (D1175): a window with a
// menu button, a button opening a dialog and a dropdown above a 100-row
// table, operated one click or key at a time. Each operation opens or closes
// a popup layer or a modal dialog and changes the status line.
package discrete

import (
	"fmt"
	"math/rand/v2"
	"slices"
	"strconv"

	"github.com/linuxsong/ambi/ui"
)

// The load's logical window size.
const (
	Width  = 900
	Height = 700
	// Rows and Columns are the size of the table below the controls.
	Rows    = 100
	Columns = 5
	// MenuItems and Options are the number of menu items and dropdown
	// options.
	MenuItems = 10
	Options   = 20
)

var (
	commands = [MenuItems]string{"Open", "Duplicate", "Rename", "Move to…", "Copy link",
		"Pin", "Archive", "Share…", "Export", "Delete"}
	columns = [Columns]string{"Name", "Owner", "Status", "Size", "Modified"}
	owners  = []string{"ada", "grace", "linus", "ken", "barbara", "edsger", "margaret"}
	states  = []string{"Draft", "In review", "Approved", "Shipped", "Blocked"}
	words   = []string{"alpha", "beta", "gamma", "delta", "kappa", "omega", "sigma", "theta"}
)

// Panel is the window content of discrete.
type Panel struct {
	rows    [Rows][Columns]string
	options []string
	option  int
	dialog  bool
	name    string
	status  string

	picks, confirms, cancels, changes int
}

// NewPanel returns discrete with its table generated from seed.
func NewPanel(seed uint64) *Panel {
	rng := rand.New(rand.NewPCG(seed, 0x64697363))
	p := &Panel{status: "Ready", name: "Quarterly report"}
	for i := range p.rows {
		p.rows[i] = [Columns]string{
			words[rng.IntN(len(words))] + "-" + strconv.Itoa(i) + ".txt",
			owners[rng.IntN(len(owners))],
			states[rng.IntN(len(states))],
			strconv.Itoa(1+rng.IntN(9000)) + " KB",
			fmt.Sprintf("2026-%02d-%02d", 1+rng.IntN(12), 1+rng.IntN(28)),
		}
	}
	for i := range Options {
		p.options = append(p.options, fmt.Sprintf("View %d: %s", i+1, words[i%len(words)]))
	}
	return p
}

// Name returns the load's name, as internal/cmd/load knows it.
func (*Panel) Name() string { return "discrete" }

// Summary counts the operations the load completed.
func (p *Panel) Summary() string {
	return fmt.Sprintf("discrete: %d rows, %d menu picks, %d dialogs confirmed, %d cancelled, %d options chosen",
		Rows, p.picks, p.confirms, p.cancels, p.changes)
}

// Render describes the window: a toolbar with the menu button "menu", the
// button "open-dialog" and the dropdown "select", the status line "status",
// the table "table" and, while open, Dialog "dialog" with the text field
// "dialog/body/name".
func (p *Panel) Render(cx *ui.Cx) ui.Element {
	th := cx.Theme()
	items := make([]ui.MenuItem, MenuItems)
	for i, c := range commands {
		items[i] = ui.MenuItem{Title: c, OnSelect: func(*ui.Cx) {
			p.picks++
			p.status = c + " (" + strconv.Itoa(p.picks) + " menu picks)"
		}}
	}
	toolbar := ui.Div().Row().Gap(8).AlignItems(ui.Center).Child(
		ui.Button("menu", "Actions").Menu(items...),
		ui.Button("open-dialog", "Rename…").OnClick(func(*ui.Cx) { p.dialog = true }),
		ui.SelectStrings("select", p.options).SelectedKey(p.options[p.option]).Width(200).OnSelect(func(_ *ui.Cx, _ string, item string) {
			if i := slices.Index(p.options, item); i >= 0 {
				p.option = i
				p.changes++
				p.status = p.options[i]
			}
		}),
		ui.Text(p.status).ID("status").Grow(1),
	)
	table := ui.Div().ID("table").Column().Grow(1).OverflowYScroll().Border(1, th.Border).Radius(th.Radius)
	header := ui.Div().Row().Background(th.Surface).Bold()
	for _, c := range columns {
		header.Child(ui.Text(c).Width(160).Padding(6))
	}
	table.Child(header)
	for i := range p.rows {
		row := ui.Div().Row()
		if i == p.option {
			row.Background(th.SurfaceHover)
		}
		for _, c := range p.rows[i] {
			row.Child(ui.Text(c).Width(160).Padding(6).Truncate())
		}
		table.Child(row)
	}
	root := ui.Div().Column().Gap(12).Padding(16).Background(th.Background).Child(toolbar, table)
	if p.dialog {
		root.Child(ui.Dialog("dialog").Title("Rename").Message("Enter a new name for the selected file.").
			Content(ui.TextField("name", p.name).Label("Name").OnChange(func(_ *ui.Cx, s string) { p.name = s })).
			Confirm("Rename", func(*ui.Cx) {
				p.dialog = false
				p.confirms++
				p.status = "Renamed to " + p.name
			}).
			Cancel("Cancel", func(*ui.Cx) {
				p.dialog = false
				p.cancels++
				p.status = "Rename cancelled"
			}))
	}
	return root
}

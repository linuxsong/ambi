package main

import (
	"fmt"
	"slices"

	"github.com/linuxsong/ambi/ui"
)

// feedbackPage shows tabs, split panes, progress indicators and toasts.
type feedbackPage struct {
	tabs           []string // query tab keys
	active         string
	next           int
	sidebar        float32
	results        float32
	progress       float32
	loading        bool
	dialog         bool
	status         string
	showWarningBar bool
	infoBarStatus  string
}

func newFeedbackPage() *feedbackPage {
	p := &feedbackPage{
		sidebar:        180,
		results:        100,
		progress:       0.4,
		loading:        true,
		status:         "No toast yet.",
		showWarningBar: true,
		infoBarStatus:  "No banner action yet.",
	}
	for i := 0; i < 3; i++ {
		p.addTab()
	}
	p.active = p.tabs[0]
	return p
}

func (p *feedbackPage) addTab() string {
	p.next++
	key := fmt.Sprint("q", p.next)
	p.tabs = append(p.tabs, key)
	return key
}

func title(key string) string { return "Query " + key[1:] }

// closeTab removes a tab, selecting its neighbor if it was selected.
func (p *feedbackPage) closeTab(cx *ui.Cx, key string) {
	i := slices.Index(p.tabs, key)
	if i < 0 {
		return
	}
	p.tabs = slices.Delete(p.tabs, i, i+1)
	if key == p.active {
		p.active = ""
		if len(p.tabs) > 0 {
			p.active = p.tabs[min(i, len(p.tabs)-1)]
		}
	}
}

func (p *feedbackPage) Render(cx *ui.Cx) ui.Element {
	th := cx.Theme()
	card := func(title string, children ...ui.Element) *ui.DivElement {
		return ui.Div().Column().Gap(12).Padding(16).Background(th.Surface).Border(1, th.Border).Radius(10).
			Child(ui.Text(title).TextRole(ui.TextRoleHeadline)).Child(children...)
	}

	// Tabs: the bar plus the app's own "+" button; the app renders the panel.
	tabs := ui.Tabs("tabs", p.active).Label("Queries").Grow(1).
		OnSelect(func(cx *ui.Cx, key string) { p.active = key }).
		OnClose(p.closeTab)
	for _, k := range p.tabs {
		tabs.Tab(k, title(k))
	}
	panel := ui.Div().ID("panel").Role(ui.RoleTabPanel).Padding(12).Height(64).Background(th.Background).Radius(6)
	if p.active == "" {
		panel.Child(ui.Text("No open queries. Press + to add one.").TextColor(th.TextMuted))
	} else {
		panel.Label(title(p.active)).Child(ui.Text("Results of " + title(p.active) + " would be shown here."))
	}
	tabsCard := card("Tabs",
		ui.Div().Row().AlignItems(ui.Center).Gap(4).
			Child(tabs).
			Child(ui.Button("add", "").Icon(ui.IconPlus).Label("New query").
				OnClick(func(cx *ui.Cx) { p.active = p.addTab() })),
		panel,
		ui.Text("Click or use Left/Right/Home/End on the focused bar; middle-click or × closes a tab.").
			FontSize(12).TextColor(th.TextMuted))

	// Split panes: a sidebar next to results stacked over details.
	pane := func(label string, bg ui.Color) *ui.DivElement {
		return ui.Div().Padding(10).Background(bg).Child(ui.Text(label).TextColor(th.TextMuted))
	}
	right := ui.Split("detail",
		ui.Pane("results", pane("Results", th.Surface)).Size(p.results).MinSize(50).Label("Results").
			OnResize(func(cx *ui.Cx, px float32) { p.results = px }),
		ui.Pane("details", pane("Details", th.Surface)).MinSize(50),
	).Vertical()
	split := ui.Split("split",
		ui.Pane("sidebar", pane(fmt.Sprintf("Sidebar (%.0fpx)", p.sidebar), th.Background)).
			Size(p.sidebar).MinSize(120).Label("Sidebar").
			OnResize(func(cx *ui.Cx, px float32) { p.sidebar = px }),
		ui.Pane("content", right).MinSize(200),
	).Height(220).Border(1, th.Border).Radius(8)

	// The workbench keeps its own pane sizes. Chat takes the remaining width.
	workbench := ui.Split("workbench",
		ui.Pane("sessions", pane("Sessions", th.Background)).Size(140).MinSize(90).MaxSize(220).Label("Sessions"),
		ui.Pane("chat", pane("Chat", th.Surface)).MinSize(120).Label("Chat"),
		ui.Pane("changes", pane("Changes", th.Background)).Size(160).MinSize(100).Label("Changes").Collapsible(),
	).Height(96).Border(1, th.Border).Radius(8)

	// Progress indicators.
	progress := card("Progress",
		ui.Div().Row().Gap(12).AlignItems(ui.Center).
			Child(ui.ProgressBar(p.progress).ID("bar").Label("Export").Grow(1)).
			Child(ui.Text(fmt.Sprintf("%.0f%%", p.progress*100)).ID("percent").Width(40).TextColor(th.TextMuted)),
		ui.Slider("amount", p.progress*100, 0, 100).Step(1).Label("Progress").
			OnChange(func(cx *ui.Cx, v float32) { p.progress = v / 100 }),
		ui.Checkbox("loading", p.loading).Text("Loading").OnToggle(func(cx *ui.Cx, v bool) { p.loading = v }))
	if p.loading {
		progress.Child(ui.ProgressBar(0).Indeterminate().ID("busy").Label("Loading results"),
			ui.Div().Row().Gap(8).AlignItems(ui.Center).
				Child(ui.Spinner().ID("spinner").Label("Loading")).
				Child(ui.Text("Loading…").TextColor(th.TextMuted)))
	}

	// Toasts, also above a modal dialog.
	toasts := card("Toasts",
		ui.Div().Row().Gap(8).FlexWrap().
			Child(ui.Button("info", "Show toast").OnClick(func(cx *ui.Cx) {
				cx.Toast(ui.Toast{Text: "Query saved"})
			})).
			Child(ui.Button("error", "Show error").OnClick(func(cx *ui.Cx) {
				cx.Toast(ui.Toast{Text: "Query failed: connection refused", Kind: ui.ToastError,
					Action: "Retry", OnAction: func(cx *ui.Cx) { p.status = "Retried." }})
			})).
			Child(ui.Button("undo", "Delete with undo").OnClick(func(cx *ui.Cx) {
				p.status = "Deleted."
				cx.Toast(ui.Toast{Text: "Query deleted", Action: "Undo", OnAction: func(cx *ui.Cx) { p.status = "Restored." }})
			})).
			Child(ui.Button("dialog", "Open dialog").OnClick(func(cx *ui.Cx) { p.dialog = true })),
		ui.Text(p.status).ID("status").TextColor(th.TextMuted)).MinHeight(150)
	if p.dialog {
		toasts.Child(ui.Dialog("dlg").Title("Dialog").Message("Toasts stay above dialogs and never take focus.").
			Content(ui.Button("toast", "Toast from dialog").OnClick(func(cx *ui.Cx) {
				cx.Toast(ui.Toast{Text: "Shown while a dialog is open"})
			})).
			Confirm("Close", nil).OnDismiss(func(cx *ui.Cx) { p.dialog = false }))
	}

	infoBars := card("Info bars",
		ui.InfoBar("info-bar-info", ui.InfoBarInformational).Title("Maintenance").
			Message("Scheduled window starts at 02:00 UTC."),
		ui.InfoBar("info-bar-success", ui.InfoBarSuccess).Title("Connected").
			Message("Cluster sync is healthy.").
			Content(ui.Text("v2.4").TextRole(ui.TextRoleCaption).TextColor(th.TextMuted)),
	)
	if p.showWarningBar {
		infoBars.Child(ui.InfoBar("info-bar-warning", ui.InfoBarWarning).Title("Disk almost full").
			Message("Less than 10% free space remains on the volume.").
			Button("Inspect", func(cx *ui.Cx) { p.infoBarStatus = "Inspected warning." }).
			OnClose(func(cx *ui.Cx) { p.showWarningBar = false; p.infoBarStatus = "Dismissed warning." }))
	} else {
		infoBars.Child(ui.Div().Row().Child(
			ui.Button("show-warning-bar", "Show warning info bar").OnClick(func(cx *ui.Cx) {
				p.showWarningBar = true
				p.infoBarStatus = "Restored warning."
			}),
		))
	}
	infoBars.Child(
		ui.InfoBar("info-bar-error", ui.InfoBarError).Title("Sync failed").
			Message("Could not reach the remote host.").
			Button("Retry", func(cx *ui.Cx) { p.infoBarStatus = "Retried sync." }),
		ui.Text(p.infoBarStatus).ID("infobar-status").TextColor(th.TextMuted),
	)

	return ui.Div().ID("feedback").Column().Gap(16).
		Child(tabsCard).
		Child(card("Split panes", split,
			ui.Text("Drag a divider, or focus it and use the arrow keys.").TextRole(ui.TextRoleCaption).TextColor(th.TextMuted))).
		Child(card("Three-pane workbench", workbench,
			ui.Text("Focus the divider beside Changes and press Enter to collapse or reopen it.").TextRole(ui.TextRoleCaption).TextColor(th.TextMuted))).
		Child(progress).
		Child(toasts).
		Child(infoBars)
}

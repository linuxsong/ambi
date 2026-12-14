package main

import "github.com/linuxsong/ambi/ui"

type titleBarPage struct{}

func (*titleBarPage) Render(cx *ui.Cx) ui.Element {
	return ui.Div().ID("title-bar").Column().Gap(12).
		Child(ui.Text("Open a separate window to try content in the title bar. On platforms without overlay support, each window uses the standard title bar.").
			TextColor(cx.Theme().TextMuted)).
		Child(ui.Div().Row().Gap(8).FlexWrap().
			Child(ui.Button("sidebar", "Sidebar and tabs").OnClick(func(cx *ui.Cx) { openTitleBarExample(cx, false) })).
			Child(ui.Button("controls", "App-placed controls").OnClick(func(cx *ui.Cx) { openTitleBarExample(cx, true) })))
}

func openTitleBarExample(cx *ui.Cx, placeControls bool) {
	opts := ui.WindowOptions{
		Title: "Title bar: sidebar and tabs", Width: 720, Height: 400, MinWidth: 560, MinHeight: 260,
		TitleBar: ui.TitleBarOverlay, TitleBarHeight: ui.TitleBarHeightTall,
	}
	if placeControls {
		opts.Title = "Title bar: app-placed controls"
		opts.TitleBarCustomHeight = 56
		opts.PlaceWindowControls = true
	}
	cx.App().OpenWindow(opts, &titleBarExample{placeControls: placeControls, selected: "overview"})
}

type titleBarExample struct {
	placeControls bool
	insetControls bool
	selected      string
}

func (v *titleBarExample) Render(cx *ui.Cx) ui.Element {
	area := cx.TitleBarArea()
	direction := cx.LayoutDirection()
	theme := cx.Theme()
	headerHeight := max(area.Height, 36)
	tabs := ui.Tabs("tabs", v.selected).Label("Workspace views").
		Tab("overview", "Overview").Tab("activity", "Activity").
		OnSelect(func(_ *ui.Cx, tab string) { v.selected = tab }).
		MarginStart(12).MarginEnd(12).LayoutDirection(direction)
	// The platform reports physical insets and control groups. Keep their
	// containing row in physical order; the tabs follow the window.
	header := ui.Div().ID("header").LayoutDirection(ui.LayoutDirectionLeftToRight).Row().MinHeight(headerHeight).AlignItems(ui.Center).Background(theme.Surface)
	startInset := area.LeftInset
	rtl := direction == ui.LayoutDirectionRightToLeft
	if v.placeControls {
		inset := float32(12)
		if v.insetControls {
			inset = 44
		}
		header.PaddingLeft(area.LeftInset + inset).PaddingRight(area.RightInset + inset).Child(ui.WindowControlsLeft())
	} else if rtl {
		startInset = area.RightInset
		header.PaddingLeft(area.LeftInset)
	} else {
		header.PaddingRight(area.RightInset)
	}
	spacer := ui.Div().Grow(1)
	if rtl {
		header.Child(spacer, tabs)
	} else {
		header.Child(tabs, spacer)
	}
	if v.placeControls {
		header.Child(ui.WindowControlsRight())
	}

	toolbar := ui.Div().ID("toolbar").Row().Height(36).AlignItems(ui.Center).PaddingX(16).Background(theme.SurfaceHover)
	status := "Standard title bar"
	if area.Height > 0 {
		toolbar.MovesWindow()
		status = "Drag this toolbar to move the window"
	}
	toolbar.Child(ui.Text(status).ID("status").TextRole(ui.TextRoleCaption).TextColor(theme.TextMuted))

	title := "Overview"
	detail := "All workspace services are running."
	if v.selected == "activity" {
		title = "Activity"
		detail = "The latest deployment completed successfully."
	}
	panel := ui.Div().ID("panel").Role(ui.RoleTabPanel).Label(title).Column().Gap(12).Padding(16).
		Child(ui.Text(title).TextRole(ui.TextRoleHeadline), ui.Text(detail))
	if v.placeControls && area.Height > 0 {
		panel.Child(ui.Checkbox("inset-controls", v.insetControls).Text("Move window controls inward").
			OnToggle(func(_ *ui.Cx, inset bool) { v.insetControls = inset }))
	}

	content := ui.Div().LayoutDirection(direction).Column().Grow(1).Child(header, toolbar, panel)
	root := ui.Div().ID("title-bar-demo").Row().SizeFull().Background(theme.Background)
	if !v.placeControls {
		sidebar := ui.Div().ID("sidebar").Column().Width(208).Shrink(0).Background(theme.Surface).
			Child(ui.Div().Row().MinHeight(headerHeight).AlignItems(ui.Center).PaddingStart(startInset + 16).
				Child(ui.Text("Workspace").ID("workspace").TextRole(ui.TextRoleBodyStrong).Truncate())).
			Child(ui.Div().Column().Gap(8).Padding(16).Child(
				ui.Text("Services").TextRole(ui.TextRoleBodyStrong),
				ui.Text("API gateway"),
				ui.Text("Background worker"),
			))
		root.Child(sidebar)
	}
	return root.Child(content)
}

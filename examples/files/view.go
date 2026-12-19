package main

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"github.com/linuxsong/ambi/ui"
)

const (
	treeRowHeight  = 26
	entryRowHeight = 26
	sizeWidth      = 80
	modifiedWidth  = 130
)

// Render describes the window.
func (b *Browser) Render(cx *ui.Cx) ui.Element {
	if !b.started {
		b.started = true
		b.expanded[b.root] = true
		b.navigate(cx, b.root)
		b.treeList.Focus(cx)
	}
	th := cx.Theme()
	return ui.Div().ID("files").Column().Background(th.Background).
		On(SelectPath.Handle(b.selectPath)).
		On(OpenPath.Handle(b.openPath)).
		On(ExpandPath.Handle(b.expand)).
		On(CollapsePath.Handle(b.collapse)).
		On(ShowInTree.Handle(b.showInTree)).
		On(CopyPath.Handle(b.copyPath)).
		On(SortBy.Handle(b.sortBy)).
		On(SetFilter.Handle(b.setFilter)).
		On(GoUp.Handle(b.goUp)).
		On(Refresh.Handle(b.refresh)).
		On(ToggleHidden.Handle(b.toggleHidden)).
		Child(ui.Div().Row().Grow(1).
			Child(b.treePane(cx)).
			Child(ui.Divider()).
			Child(b.mainPane(cx)).
			Child(ui.Divider()).
			Child(b.previewPane(cx))).
		Child(b.statusBar(cx))
}

func focusBorder(th *ui.Theme) func(s *ui.Style) {
	return func(s *ui.Style) { s.BorderColor(th.Focus) }
}

func (b *Browser) treePane(cx *ui.Cx) ui.Element {
	th := cx.Theme()
	rows := b.treeRows()
	key := func(r treeRow) string {
		if r.placeholder {
			return "loading-" + b.key(r.path)
		}
		return b.key(r.path)
	}
	return ui.Div().ID("tree").Column().Width(240).Shrink(0).Background(th.Surface).
		Role(ui.RoleTree).Label("Folders").OnKeyDown(b.treeKeys).
		Child(ui.Text("Folders").TextRole(ui.TextRoleCaption).Bold().TextColor(th.TextMuted).PaddingX(10).PaddingY(6)).
		Child(ui.List("nodes", ui.Slice(rows, key), b.treeRow).RowHeight(treeRowHeight).Grow(1).Ref(&b.treeList).
			Border(1, ui.Transparent).FocusStyle(focusBorder(th)).
			Selected(slices.IndexFunc(rows, func(r treeRow) bool { return r.path == b.cur && !r.placeholder })).
			OnSelect(func(cx *ui.Cx, i int) {
				if !rows[i].placeholder {
					b.navigate(cx, rows[i].path)
				}
			}))
}

func (b *Browser) treeRow(cx *ui.Cx, r treeRow, _ int) ui.Element {
	th := cx.Theme()
	indent := float32(6 + 14*r.depth)
	if r.placeholder {
		return ui.Div().Row().AlignItems(ui.Center).HeightFull().PaddingLeft(indent + 20).
			Child(ui.Text("Loading…").TextRole(ui.TextRoleCaption).TextColor(th.TextMuted))
	}
	item := ui.Div().Row().AlignItems(ui.Center).Gap(4).HeightFull().PaddingLeft(indent).PaddingRight(8).
		Role(ui.RoleTreeItem).Label(r.name)
	chev := ui.Div().Size(16).Shrink(0).AlignItems(ui.Center).JustifyContent(ui.Center)
	if r.hasKids {
		item.Expanded(r.expanded)
		icon, call := ui.IconChevronForward, ExpandPath.With(r.path)
		if r.expanded {
			icon, call = ui.IconChevronDown, CollapsePath.With(r.path)
		}
		chev.ID("chev").Role(ui.RoleButton).Label("Toggle").Cursor(ui.CursorPointer).
			Action(call).Child(ui.Icon(icon).FontSize(12).TextColor(th.TextMuted))
	}
	return item.Child(chev).
		Child(ui.Icon(ui.IconFolder).FontSize(13).TextColor(th.Accent)).
		Child(ui.Text(r.name).Truncate().Grow(1))
}

func (b *Browser) mainPane(cx *ui.Cx) ui.Element {
	th := cx.Theme()
	toolbar := ui.Div().Row().AlignItems(ui.Center).Gap(8).Padding(8).Background(th.Surface).
		Child(b.breadcrumbs(cx)).
		Child(ui.TextField("filter", b.filter).Placeholder("Filter").Label("Filter").Width(180).
			OnChange(func(cx *ui.Cx, s string) { b.filter = s; b.filterChanged(cx) }))
	return ui.Div().ID("main").Column().Grow(1).MinWidth(0).
		Child(toolbar).
		Child(ui.Divider()).
		Child(b.listPane(cx))
}

func (b *Browser) breadcrumbs(cx *ui.Cx) ui.Element {
	th := cx.Theme()
	crumbs := ui.Div().ID("crumbs").Row().AlignItems(ui.Center).Gap(2).Grow(1).MinWidth(0).OverflowHidden()
	paths := []string{b.root}
	if rel, err := filepath.Rel(b.root, b.cur); err == nil && rel != "." {
		p := b.root
		for _, part := range strings.Split(rel, string(filepath.Separator)) {
			p = filepath.Join(p, part)
			paths = append(paths, p)
		}
	}
	for i, p := range paths {
		if i > 0 {
			crumbs.Child(ui.Icon(ui.IconChevronForward).FontSize(12).TextColor(th.TextMuted))
		}
		name := filepath.Base(p)
		btn := ui.Button(fmt.Sprintf("c%d", i), name).Action(OpenPath.With(p)).Tooltip(p)
		if i == len(paths)-1 {
			btn.Bold()
		}
		crumbs.Child(btn)
	}
	return crumbs
}

func (b *Browser) listPane(cx *ui.Cx) ui.Element {
	th := cx.Theme()
	vis, msg := b.visible(), ""
	switch {
	case b.loading[b.cur] != 0:
		msg = "Loading…"
	case b.dirErr[b.cur] != "":
		msg = "Cannot open folder: " + b.dirErr[b.cur]
	case len(vis) == 0 && b.filter != "":
		msg = "No matches."
	case len(vis) == 0:
		msg = "This folder is empty."
	}
	if msg != "" {
		vis = nil
	}
	muted := func(t *ui.TextElement) ui.Element { return t.TextColor(th.TextMuted).Truncate() }
	// The table stays mounted while a message covers its rows, so it keeps
	// focus when a folder is opened with Enter.
	table := ui.Table("entries", ui.Slice(vis, func(e Entry) string { return e.Name }),
		ui.Col(colName, "Name", b.nameCell).MinWidth(120).Sortable(),
		ui.Col(colSize, "Size", func(cx *ui.Cx, e Entry, _ int) ui.Element {
			if e.IsDir {
				return muted(ui.Text("—").Label("Folder"))
			}
			return muted(ui.Text(formatSize(e.Size)))
		}).Width(sizeWidth).Align(ui.End).Sortable(),
		ui.Col(colModified, "Modified", func(cx *ui.Cx, e Entry, _ int) ui.Element {
			return muted(ui.Text(formatTime(e.Mod)))
		}).Width(modifiedWidth).Sortable(),
	).RowHeight(entryRowHeight).Grow(1).Border(1, ui.Transparent).FocusStyle(focusBorder(th)).Ref(&b.entryList).
		Sort(ui.TableSort{ColumnID: b.sortCol, Descending: b.sortDesc}).
		MultiSort(false).
		OnSort(func(cx *ui.Cx, sorts []ui.TableSort) {
			if len(sorts) > 0 {
				b.setSort(cx, sorts[0].ColumnID, sorts[0].Descending)
			}
		}).
		Selected(slices.IndexFunc(vis, func(e Entry) bool { return e.Name == b.selName })).
		OnSelect(func(cx *ui.Cx, i int) { b.selectName(cx, vis[i].Name) }).
		OnActivate(func(cx *ui.Cx, i int) { b.open(cx, vis[i]) }).
		OnRowContextMenu(func(cx *ui.Cx, e Entry, _ int, x, y float32) {
			// Runs before the menu opens: the row is selected.
			b.entryList.Focus(cx)
			b.selectName(cx, e.Name)
		}).
		RowContextMenu(func(cx *ui.Cx, e Entry, _ int) []ui.MenuItem {
			return []ui.MenuItem{
				{ID: "copy-path", Title: "Copy Path", Action: CopyPath.With(e.Path)},
				{ID: "show-in-tree", Title: "Show in Tree", Action: ShowInTree.With(e.Path)},
			}
		})
	body := ui.Div().Column().Grow(1).Child(table)
	if msg != "" {
		// Below the header row, which stays usable.
		body.Child(ui.Div().Absolute().Inset(0).Top(entryRowHeight + 2).AlignItems(ui.Center).JustifyContent(ui.Center).
			Child(ui.Text(msg).ID("message").TextColor(th.TextMuted)))
	}
	return ui.Div().ID("list").Column().Grow(1).Background(th.Surface).
		Role(ui.RoleGroup).Label("Entries").OnKeyDown(b.listKeys).
		Child(body)
}

func (b *Browser) nameCell(cx *ui.Cx, e Entry, _ int) ui.Element {
	th := cx.Theme()
	icon := ui.Icon(ui.IconFile).TextColor(th.TextMuted)
	if e.IsDir {
		icon = ui.Icon(ui.IconFolder).TextColor(th.Accent)
	}
	cell := ui.Div().Row().AlignItems(ui.Center).Gap(6).Grow(1).MinWidth(0).
		Child(icon.FontSize(13)).
		Child(ui.Text(e.Name).Truncate().Grow(1))
	return cell
}

func (b *Browser) previewPane(cx *ui.Cx) ui.Element {
	th := cx.Theme()
	pane := ui.Div().ID("preview").Column().Gap(8).Padding(12).Width(320).Shrink(0).Background(th.Surface)
	p := b.prev
	muted := func(id, s string) ui.Element { return ui.Text(s).ID(id).TextColor(th.TextMuted) }
	switch p.kind {
	case previewNone:
		return pane.JustifyContent(ui.Center).AlignItems(ui.Center).Child(muted("message", "Select a file to preview."))
	case previewLoading:
		return pane.Child(ui.Text(p.entry.Name).ID("title").TextRole(ui.TextRoleBodyStrong).Truncate()).Child(muted("message", "Loading preview…"))
	}
	pane.Child(ui.Text(p.entry.Name).ID("title").TextRole(ui.TextRoleBodyStrong).Truncate())
	switch p.kind {
	case previewImage:
		pane.Child(ui.Image(p.img).ID("image").Fit(ui.FitContain).WidthFull().Height(260).Label(p.entry.Name)).
			Child(muted("dimensions", fmt.Sprintf("%d × %d pixels", p.imgW, p.imgH)))
	case previewText:
		pane.Child(ui.Div().ID("scroll").Grow(1).OverflowYScroll().Background(th.Background).Radius(4).Padding(8).
			Child(ui.Text(p.text).ID("text").Mono().FontSize(12).Selectable()))
		if p.truncated {
			pane.Child(muted("truncated", fmt.Sprintf("Showing the first %d lines.", maxTextLines)))
		}
	case previewError:
		pane.Child(ui.Text(p.err).ID("error").TextColor(th.Danger))
	}
	kind := "File"
	if p.entry.IsDir {
		kind = "Folder"
	}
	info := ui.Div().ID("info").Column().Gap(4).FontSize(12).
		Child(muted("kind", kind)).
		Child(muted("modified", "Modified "+formatTime(p.entry.Mod))).
		Child(muted("mode", p.entry.Mode.String())).
		Child(ui.Text(p.entry.Path).ID("path").FontSize(11).TextColor(th.TextMuted))
	if !p.entry.IsDir {
		info.Child(muted("size", formatSize(p.entry.Size)))
	}
	return pane.Child(info)
}

func (b *Browser) statusBar(cx *ui.Cx) ui.Element {
	th := cx.Theme()
	var msg string
	switch {
	case b.loading[b.cur] != 0:
		msg = "Loading " + b.cur + "…"
	case b.dirErr[b.cur] != "":
		msg = b.dirErr[b.cur]
	default:
		total, hidden := 0, 0
		for _, e := range b.dirs[b.cur] {
			total++
			if e.Hidden() && !b.showHidden {
				hidden++
			}
		}
		msg = fmt.Sprintf("%d of %d items", len(b.visible()), total)
		if hidden > 0 {
			msg += fmt.Sprintf(" (%d hidden)", hidden)
		}
	}
	if b.status != "" {
		msg += " · " + b.status
	}
	return ui.Div().ID("statusbar").Row().PaddingX(10).Height(24).AlignItems(ui.Center).Shrink(0).
		FontSize(12).TextColor(th.TextMuted).Background(th.Surface).
		Child(ui.Text(msg).ID("status").Truncate())
}

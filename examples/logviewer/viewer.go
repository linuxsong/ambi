package main

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strconv"

	"github.com/linuxsong/ambi/ui"
)

// Actions available to keys, menus and Agents.
var (
	OpenFile      = ui.NewAction("logview.open", ui.Sensitive)
	OpenPath      = ui.NewActionOf[string]("logview.open_path", ui.Sensitive)
	SetQuery      = ui.NewActionOf[string]("logview.search", ui.Interact)
	ToggleLevel   = ui.NewActionOf[string]("logview.toggle_level", ui.Interact)
	SelectLine    = ui.NewActionOf[int]("logview.select", ui.Interact)
	MoveSelection = ui.NewActionOf[int]("logview.move", ui.Interact)
	CopySelected  = ui.NewAction("logview.copy", ui.Interact)
	FocusSearch   = ui.NewAction("logview.focus_search", ui.Interact)
)

const rowHeight = 22

// Viewer is the root view of the log viewer.
type Viewer struct {
	log      *Log
	loading  float64 // progress while loading, < 0 when idle
	loadErr  string
	openID   uint64 // rejects picker callbacks superseded by a newer open
	query    Query
	search   string // bound to the search field
	visible  []int32
	filtered bool // a filter computation is running
	selected int  // line number, -1 when none
	status   string

	// Refs to the line list and the search field.
	lines, searchField ui.Ref
}

// NewViewer returns an empty viewer.
func NewViewer() *Viewer { return &Viewer{loading: -1, selected: -1} }

// SetLog installs a loaded log (UI thread).
func (v *Viewer) SetLog(l *Log) {
	v.log, v.loading, v.loadErr, v.selected = l, -1, "", -1
	v.visible = nil
}

func (v *Viewer) open(cx *ui.Cx, path string) error {
	v.load(cx, ui.LocalFile(path))
	return nil
}

func (v *Viewer) chooseFile(cx *ui.Cx) error {
	v.openID++
	id, window, h := v.openID, cx.WindowContext(), cx.Handle()
	cx.App().OpenFiles(window, ui.OpenFileOptions{Title: "Open log"}, func(files []ui.FileHandle, err error) {
		// A closed window drops Handle.Update. Keep ownership until the task starts.
		closeFiles := func() { _ = ui.FilesPackage(files...).Close() }
		stop := context.AfterFunc(window, closeFiles)
		h.Update(func(cx *ui.Cx) {
			if !stop() {
				return
			}
			if id == v.openID && err == nil && len(files) == 1 {
				v.load(cx, files[0])
				return
			}
			closeFiles()
			if id == v.openID && err != nil && !errors.Is(err, ui.ErrCanceled) {
				cx.CancelTask("load")
				v.loading, v.loadErr = -1, err.Error()
			}
		})
	})
	return nil
}

func (v *Viewer) load(cx *ui.Cx, file ui.FileHandle) {
	v.openID++
	v.loading, v.loadErr = 0, ""
	h := cx.Handle()
	cx.Task("load", func(ctx context.Context) func(*ui.Cx) {
		l, err := loadFile(ctx, file, func(p float64) {
			h.Update(func(*ui.Cx) {
				// Progress is posted separately from the task's guarded result.
				if ctx.Err() == nil {
					v.loading = p
				}
			})
		})
		return func(cx *ui.Cx) {
			if err != nil {
				v.loading, v.loadErr = -1, err.Error()
				return
			}
			v.SetLog(l)
			v.refilter(cx)
		}
	})
}

// refilter recomputes the visible lines in the background; results from
// superseded queries are dropped.
func (v *Viewer) refilter(cx *ui.Cx) {
	if v.log == nil {
		return
	}
	q, l := v.query, v.log
	if l.Len() < 50000 { // small logs: filter synchronously
		cx.CancelTask("filter")
		v.visible, _ = l.Filter(q, nil)
		v.filtered = false
		return
	}
	v.filtered = true
	cx.Task("filter", func(ctx context.Context) func(*ui.Cx) {
		res, ok := l.Filter(q, func() bool { return ctx.Err() != nil })
		if !ok {
			return nil
		}
		return func(*ui.Cx) { v.visible, v.filtered = res, false }
	})
}

func (v *Viewer) setQuery(cx *ui.Cx, text string) error {
	v.search = text
	v.query.Text = text
	v.refilter(cx)
	return nil
}

func (v *Viewer) toggleLevel(cx *ui.Cx, name string) error {
	for l := LevelDebug; l <= LevelError; l++ {
		if l.String() == name {
			v.query.Levels[l] = !v.query.Levels[l]
			v.refilter(cx)
			return nil
		}
	}
	return fmt.Errorf("unknown level %q", name)
}

// position returns the index of the selected line in visible, or -1.
func (v *Viewer) position() int {
	// Filter emits line numbers in order, and Index limits logs to < 2 GiB.
	if i, ok := slices.BinarySearch(v.visible, int32(v.selected)); ok {
		return i
	}
	return -1
}

func (v *Viewer) selectLine(cx *ui.Cx, line int) error {
	if v.log == nil || line < 0 || line >= v.log.Len() {
		return fmt.Errorf("no line %d", line)
	}
	v.selected = line
	if pos := v.position(); pos >= 0 {
		v.lines.ScrollToIndex(cx, pos, ui.ScrollOptions{})
	}
	return nil
}

func (v *Viewer) move(cx *ui.Cx, delta int) error {
	if len(v.visible) == 0 {
		return nil
	}
	pos := v.position()
	if pos < 0 { // nothing selected: down/end start above the top, up/home below the end
		pos = -1
		if delta < 0 {
			pos = len(v.visible)
		}
	}
	pos = max(0, min(len(v.visible)-1, pos+delta))
	return v.selectLine(cx, int(v.visible[pos]))
}

func (v *Viewer) copySelected(cx *ui.Cx) error {
	if v.log == nil || v.selected < 0 {
		return nil
	}
	if err := cx.App().WriteClipboard(ui.TextPackage(v.log.Line(v.selected))); err != nil {
		v.status = "Copy failed: " + err.Error()
		return err
	}
	v.status = fmt.Sprintf("Copied line %d", v.selected+1)
	return nil
}

func (v *Viewer) keys(cx *ui.Cx, e ui.KeyEvent) bool {
	if e.Mods != 0 {
		return false
	}
	page := 20
	switch e.Key {
	case "down":
		v.move(cx, 1)
	case "up":
		v.move(cx, -1)
	case "pagedown":
		v.move(cx, page)
	case "pageup":
		v.move(cx, -page)
	case "home":
		v.move(cx, -len(v.visible))
	case "end":
		v.move(cx, len(v.visible))
	default:
		return false
	}
	return true
}

var levelColors = map[Level]ui.Color{
	LevelDebug: ui.RGB(0x7b8794),
	LevelInfo:  ui.RGB(0x2f6fde),
	LevelWarn:  ui.RGB(0xc77d00),
	LevelError: ui.RGB(0xc8382c),
}

// Render describes the viewer window.
func (v *Viewer) Render(cx *ui.Cx) ui.Element {
	th := cx.Theme()
	root := ui.Div().ID("viewer").Column().Background(th.Background).
		On(OpenFile.Handle(v.chooseFile)).
		On(OpenPath.Handle(v.open)).
		On(SetQuery.Handle(v.setQuery)).
		On(ToggleLevel.Handle(v.toggleLevel)).
		On(SelectLine.Handle(v.selectLine)).
		On(MoveSelection.Handle(v.move)).
		On(CopySelected.Handle(v.copySelected)).
		On(FocusSearch.Handle(func(cx *ui.Cx) error { v.searchField.Focus(cx); return nil })).
		OnKeyDown(v.keys)
	return root.Child(v.toolbar(cx)).Child(v.body(cx)).Child(v.detail(cx)).Child(v.statusBar(cx))
}

func (v *Viewer) toolbar(cx *ui.Cx) ui.Element {
	th := cx.Theme()
	bar := ui.Div().ID("toolbar").Row().AlignItems(ui.Center).Gap(8).Padding(8).
		Background(th.Surface).Border(1, th.Border).
		Child(ui.Button("open", "Open…").Action(OpenFile)).
		Child(ui.TextField("search", v.search).Placeholder("Search").Width(260).Ref(&v.searchField).
			OnChange(func(cx *ui.Cx, s string) { v.search = s; v.query.Text = s; v.refilter(cx) }))
	for l := LevelDebug; l <= LevelError; l++ {
		bar.Child(ui.Checkbox("level-"+l.String(), v.query.Levels[l]).Text(l.String()).
			Action(ToggleLevel.With(l.String())))
	}
	name := "No file"
	if v.log != nil {
		name = filepath.Base(v.log.Name)
	}
	return bar.Child(ui.Spacer()).Child(ui.Text(name).ID("file").TextColor(th.TextMuted).Truncate().Shrink(1))
}

func (v *Viewer) body(cx *ui.Cx) ui.Element {
	th := cx.Theme()
	center := func(msg string) ui.Element {
		return ui.Div().ID("empty").Grow(1).AlignItems(ui.Center).JustifyContent(ui.Center).
			Child(ui.Text(msg).ID("message").TextColor(th.TextMuted))
	}
	switch {
	case v.loading >= 0:
		return center(fmt.Sprintf("Loading… %d%%", int(v.loading*100)))
	case v.loadErr != "":
		return center("Error: " + v.loadErr)
	case v.log == nil:
		return center("Open a log file to begin (mod-o).")
	case v.filtered && len(v.visible) == 0:
		return center("Filtering…")
	case len(v.visible) == 0:
		return center("No matching lines.")
	}
	digits := len(strconv.Itoa(v.log.Len()))
	model := lineModel{v: v}
	return ui.List("lines", model, func(cx *ui.Cx, n int32, _ int) ui.Element {
		line := int(n)
		lvl := v.log.Level(line)
		row := ui.Div().ID("line").Row().AlignItems(ui.Center).Gap(10).PaddingX(10).HeightFull().
			Mono().FontSize(12.5).
			HoverStyle(func(s *ui.Style) { s.Background(th.SurfaceHover) }).
			OnClick(func(cx *ui.Cx) { v.selectLine(cx, line) }).
			Selected(line == v.selected).
			Child(ui.Text(fmt.Sprintf("%*d", digits, line+1)).TextColor(th.TextMuted).Shrink(0)).
			Child(ui.Text(lvl.String()).Width(44).Shrink(0).TextColor(levelColors[lvl]).Bold()).
			Child(ui.Text(v.log.Line(line)).Truncate().Grow(1))
		if line == v.selected {
			row.Background(th.Selection).HoverStyle(func(s *ui.Style) { s.Background(th.Selection) })
		}
		return row
	}).RowHeight(rowHeight).Grow(1).Background(th.Surface).Ref(&v.lines)
}

// lineModel exposes the filtered line numbers as a ListModel.
type lineModel struct{ v *Viewer }

func (m lineModel) Len() int         { return len(m.v.visible) }
func (m lineModel) Key(i int) string { return strconv.Itoa(int(m.v.visible[i])) }
func (m lineModel) Item(i int) int32 { return m.v.visible[i] }

func (v *Viewer) detail(cx *ui.Cx) ui.Element {
	if v.log == nil || v.selected < 0 {
		return nil
	}
	th := cx.Theme()
	return ui.Div().ID("detail").Column().Gap(6).Padding(10).MaxHeight(160).OverflowYScroll().
		Background(th.Surface).Border(1, th.Border).
		Child(ui.Div().Row().AlignItems(ui.Center).Gap(8).
			Child(ui.Text(fmt.Sprintf("Line %d", v.selected+1)).TextRole(ui.TextRoleBodyStrong)).
			Child(ui.Spacer()).
			Child(ui.Button("copy", "Copy").Action(CopySelected))).
		Child(ui.Text(v.log.Line(v.selected)).ID("text").Mono().FontSize(12.5).Selectable())
}

func (v *Viewer) statusBar(cx *ui.Cx) ui.Element {
	th := cx.Theme()
	msg := v.status
	if v.log != nil {
		counts := fmt.Sprintf("%d of %d lines", len(v.visible), v.log.Len())
		if msg != "" {
			msg = counts + " · " + msg
		} else {
			msg = counts
		}
	}
	return ui.Div().ID("statusbar").Row().PaddingX(10).Height(24).AlignItems(ui.Center).
		FontSize(12).TextColor(th.TextMuted).
		Child(ui.Text(msg).ID("status"))
}

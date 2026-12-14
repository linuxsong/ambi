// Package scroll is the scrolling load of docs/adr/草案-性能测量与剖析.md
// §4 (D1172). It has two windows:
//
//   - scroll-list: a virtualized List of 100,000 file entries, each row an
//     icon, a name, an occasional status badge, a kind, a size and a date;
//   - scroll-log: a log viewer of 1,000,000 lines, each row a line number,
//     a colored level and the truncated line in a monospaced font.
//
// Rows are uniform and highlight on hover. The loads do not move by
// themselves: a driver scrolls them with platform input (precise scrolling
// where the platform injects it, wheel notches elsewhere) and jumps far
// with the Jump action, which an Agent invokes. Virtualized rows outside the
// viewport are not built, so the Agent's scroll_to cannot reach them.
package scroll

import (
	"fmt"
	"strconv"

	"github.com/linuxsong/ambi/ui"
)

const (
	ListRows = 100_000   // rows of scroll-list
	LogLines = 1_000_000 // lines of scroll-log

	// Width and Height are the logical size of the load's window.
	Width, Height = 1000, 800

	listRowHeight = 28
	logRowHeight  = 20
)

// Jump scrolls the load's list so that a row, its argument, is in view,
// as clicking far down a scroll bar or "go to line" does. Agents invoke it
// as {"action": "scroll.jump", "arg": 99999}.
var Jump = ui.NewActionOf[int]("scroll.jump", ui.Interact)

// View is the window content of a scrolling load.
type View struct {
	name  string
	files []file
	log   *logText
	list  ui.Ref
	jumps int
}

// NewList returns scroll-list with entries generated from seed.
func NewList(seed uint64) *View {
	return &View{name: "scroll-list", files: newFiles(seed, ListRows)}
}

// NewLog returns scroll-log with lines generated from seed. The load has
// LogLines lines; tests may ask for fewer.
func NewLog(seed uint64, lines int) *View {
	return &View{name: "scroll-log", log: newLog(seed, lines)}
}

// Name returns the load's name, as internal/cmd/load knows it.
func (v *View) Name() string { return v.name }

// Len returns the number of rows.
func (v *View) Len() int {
	if v.log != nil {
		return v.log.len()
	}
	return len(v.files)
}

// RowHeight returns the uniform height of a row.
func (v *View) RowHeight() float32 {
	if v.log != nil {
		return logRowHeight
	}
	return listRowHeight
}

// Summary describes what the load showed and how it was driven.
func (v *View) Summary() string {
	return fmt.Sprintf("%s: %d rows, %d jumps", v.name, v.Len(), v.jumps)
}

// Render describes the window: a header and the list, whose full ID is
// "list".
func (v *View) Render(cx *ui.Cx) ui.Element {
	th := cx.Theme()
	title, count := "Files", strconv.Itoa(v.Len())+" items"
	if v.log != nil {
		title, count = "service.log", strconv.Itoa(v.Len())+" lines"
	}
	header := ui.Div().ID("header").Row().AlignItems(ui.Center).Gap(10).PaddingX(12).Height(40).Shrink(0).
		Background(th.Surface).BorderBottomWidth(1).BorderColor(th.Border).
		Child(ui.Text(title).Bold()).
		Child(ui.Text(count).TextColor(th.TextMuted))
	var list ui.Element
	if v.log != nil {
		list = v.logList(th)
	} else {
		list = v.fileList(th)
	}
	return ui.Div().Column().Background(th.Background).On(Jump.Handle(v.jump)).Child(header).Child(list)
}

func (v *View) jump(cx *ui.Cx, row int) error {
	if row < 0 || row >= v.Len() {
		return fmt.Errorf("scroll.jump: row %d is outside [0, %d)", row, v.Len())
	}
	v.jumps++
	v.list.ScrollToIndex(cx, row, ui.ScrollOptions{})
	return nil
}

var (
	iconColors = [len(kinds)]ui.Color{ui.RGB(0x2f6fde), ui.RGB(0x6b7280), ui.RGB(0xc2410c), ui.RGB(0xa16207),
		ui.RGB(0x4b5563), ui.RGB(0x0f766e), ui.RGB(0x9333ea), ui.RGB(0x15803d)}
	badgeColors = [len(badges)]ui.Color{ui.RGB(0xc77d00), ui.RGB(0x15803d), ui.RGB(0xc8382c), ui.RGB(0x2f6fde)}
	levelColors = [...]ui.Color{ui.RGB(0x7b8794), ui.RGB(0x2f6fde), ui.RGB(0xc77d00), ui.RGB(0xc8382c)}
)

// fileModel keys the entries by name, which is unique.
type fileModel []file

func (m fileModel) Len() int         { return len(m) }
func (m fileModel) Key(i int) string { return m[i].name }
func (m fileModel) Item(i int) *file { return &m[i] }

func (v *View) fileList(th *ui.Theme) ui.Element {
	hover := func(s *ui.Style) { s.Background(th.SurfaceHover) }
	return ui.List("list", fileModel(v.files), func(_ *ui.Cx, f *file, _ int) ui.Element {
		row := ui.Div().ID("row").Row().AlignItems(ui.Center).Gap(10).PaddingX(12).HeightFull().
			HoverStyle(hover).
			Child(ui.Div().ID("icon").Width(16).Height(16).Radius(3).Shrink(0).Background(iconColors[f.icon])).
			Child(ui.Text(f.name).Truncate().Grow(1))
		if f.badge != 0 {
			row.Child(ui.Div().ID("badge").Row().AlignItems(ui.Center).PaddingX(6).Height(18).Radius(9).Shrink(0).
				Background(badgeColors[f.badge-1]).
				Child(ui.Text(badges[f.badge-1]).FontSize(11).TextColor(ui.RGB(0xffffff))))
		}
		return row.
			Child(ui.Text(f.kind).Width(100).Shrink(0).TextColor(th.TextMuted).Truncate()).
			Child(ui.Text(f.size).Width(70).Shrink(0).TextColor(th.TextMuted)).
			Child(ui.Text(f.modified).Width(120).Shrink(0).TextColor(th.TextMuted))
	}).RowHeight(listRowHeight).Grow(1).Ref(&v.list)
}

// lineModel keys the lines by number, as a log viewer does.
type lineModel struct{ log *logText }

func (m lineModel) Len() int         { return m.log.len() }
func (m lineModel) Key(i int) string { return strconv.Itoa(i) }
func (m lineModel) Item(i int) int   { return i }

func (v *View) logList(th *ui.Theme) ui.Element {
	hover := func(s *ui.Style) { s.Background(th.SurfaceHover) }
	digits := len(strconv.Itoa(v.log.len()))
	return ui.List("list", lineModel{v.log}, func(_ *ui.Cx, i, _ int) ui.Element {
		level := v.log.levels[i]
		return ui.Div().ID("line").Row().AlignItems(ui.Center).Gap(10).PaddingX(10).HeightFull().
			Mono().FontSize(12.5).HoverStyle(hover).
			Child(ui.Text(string(appendPadded(nil, i+1, digits, ' '))).TextColor(th.TextMuted).Shrink(0)).
			Child(ui.Text(level.String()).Width(44).Shrink(0).TextColor(levelColors[level]).Bold()).
			Child(ui.Text(v.log.line(i)).Truncate().Grow(1))
	}).RowHeight(logRowHeight).Grow(1).Background(th.Surface).Ref(&v.list)
}

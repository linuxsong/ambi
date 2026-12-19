package main

import (
	"fmt"
	"image"
	"image/color"
	"math"
	"slices"
	"unicode/utf8"

	"github.com/linuxsong/ambi/ui"
)

// visualsPage shows shadows, rounded clipping, images and popups.
type visualsPage struct {
	avatar  *ui.ImageData
	images  *imageSourcesPage
	sizes   []string
	size    int
	lastCmd string
	wrap    bool
	zoom    int
}

func newVisualsPage() *visualsPage {
	return &visualsPage{
		avatar: ui.NewImage(gradient(128)),
		images: newImageSourcesPage(),
		sizes:  []string{"Small", "Medium", "Large", "Extra large"},
		size:   1,
		zoom:   100,
	}
}

// gradient draws a colorful test image.
func gradient(n int) image.Image {
	img := image.NewRGBA(image.Rect(0, 0, n, n))
	for y := 0; y < n; y++ {
		for x := 0; x < n; x++ {
			fx, fy := float64(x)/float64(n), float64(y)/float64(n)
			r := uint8(255 * (0.5 + 0.5*math.Sin(6*fx)))
			g := uint8(255 * fy)
			b := uint8(255 * (0.5 + 0.5*math.Cos(5*(fx+fy))))
			img.SetRGBA(x, y, color.RGBA{r, g, b, 255})
		}
	}
	return img
}

// paste reads the clipboard from the context menu. The menu is drawn by
// ambi, so macOS does not see it as paste UI: with pasteboard privacy on,
// the system may ask the user before the read (ADR-024 3.3).
func (p *visualsPage) paste(cx *ui.Cx) {
	want := cx.App().ClipboardFormats() & (ui.DataFormatText | ui.DataFormatImage)
	if want == 0 {
		p.lastCmd = "Paste: clipboard empty"
		return
	}
	p.lastCmd = "Paste: reading…"
	h := cx.Handle()
	cx.App().ReadClipboard(cx.WindowContext(), want, func(c ui.DataPackage, err error) {
		h.Update(func(*ui.Cx) { p.lastCmd = pasteSummary(c, err) })
	})
}

func pasteSummary(c ui.DataPackage, err error) string {
	switch {
	case err != nil:
		return "Paste failed: " + err.Error()
	case c.Image != nil:
		b := c.Image.Bounds()
		return fmt.Sprintf("Paste: %d×%d image", b.Dx(), b.Dy())
	case c.Text != "":
		return fmt.Sprintf("Paste: %d characters", utf8.RuneCountInString(c.Text))
	}
	return "Paste: clipboard empty"
}

func (p *visualsPage) Render(cx *ui.Cx) ui.Element {
	th := cx.Theme()
	card := func(title, body string, shadow func(*ui.DivElement) *ui.DivElement) ui.Element {
		return shadow(ui.Div().Column().Gap(6).Padding(16).Width(180).Background(th.Surface).Radius(10)).
			Child(ui.Text(title).TextRole(ui.TextRoleBodyStrong)).Child(ui.Text(body).TextColor(th.TextMuted).TextRole(ui.TextRoleCaption))
	}
	cmd := func(label string) func(cx *ui.Cx) { return func(cx *ui.Cx) { p.lastCmd = label } }
	area := ui.Div().ID("canvas").Focusable().Height(120).Background(th.Surface).Border(1, th.Border).Radius(8).
		AlignItems(ui.Center).JustifyContent(ui.Center).
		ContextMenu(func(cx *ui.Cx) []ui.MenuItem {
			return []ui.MenuItem{
				{ID: "cut", Title: "Cut", Keys: "mod-x", OnSelect: cmd("Cut")},
				{ID: "copy", Title: "Copy", Keys: "mod-c", OnSelect: cmd("Copy")},
				{ID: "paste", Title: "Paste", Keys: "mod-v", OnSelect: p.paste},
			}
		}).
		Child(ui.Text("Right-click here for a context menu (or focus it and press Shift-F10)").TextColor(th.TextMuted))
	zoom := ui.MenuRadioGroup("level", p.zoom).
		Item(75, ui.MenuItem{ID: "75", Title: "75%"}).
		Item(100, ui.MenuItem{ID: "100", Title: "100%"}).
		Item(125, ui.MenuItem{ID: "125", Title: "125%"}).
		OnSelect(func(cx *ui.Cx, v int) { p.zoom, p.lastCmd = v, fmt.Sprintf("Zoom %d%%", v) })
	// A menu button: separators, a disabled item, checkbox and radio items,
	// shortcut hints and a submenu.
	view := ui.Button("view", "View").Menu(
		ui.MenuItem{ID: "refresh", Title: "Refresh", Keys: "mod-r", OnSelect: cmd("Refresh")},
		ui.MenuItem{ID: "export", Title: "Export…", Keys: "mod-shift-e", Disabled: true},
		ui.MenuSeparator,
		ui.MenuCheckboxItem(p.wrap, ui.MenuItem{ID: "wrap", Title: "Wrap lines", OnSelect: func(cx *ui.Cx) { p.wrap, p.lastCmd = !p.wrap, "Toggle wrap" }}),
		ui.MenuItem{ID: "zoom", Title: "Zoom", Items: []ui.MenuItem{zoom}},
		ui.MenuSeparator,
		ui.MenuItem{ID: "reset", Title: "Reset view", OnSelect: cmd("Reset view")},
	)
	more := ui.Button("more", "").Icon(ui.IconMore).Label("More").Menu(
		ui.MenuItem{ID: "about", Title: "About ambi", OnSelect: cmd("About")},
	)
	status := "No command yet."
	if p.lastCmd != "" {
		status = "Last command: " + p.lastCmd
	}
	iconPair := func(label string, first, second *ui.IconElement) *ui.DivElement {
		direction := cx.LayoutDirection()
		return ui.Div().Column().Gap(4).Child(
			ui.Text(label).TextRole(ui.TextRoleCaption).TextColor(th.TextMuted),
			ui.Div().LayoutDirection(ui.LayoutDirectionLeftToRight).Row().Gap(8).
				Child(first.LayoutDirection(direction).FontSize(20), second.LayoutDirection(direction).FontSize(20)))
	}
	icons := ui.Div().Row().Gap(24).Child(
		iconPair("Left / Right", ui.Icon(ui.IconChevronLeft), ui.Icon(ui.IconChevronRight)),
		iconPair("Backward / Forward", ui.Icon(ui.IconChevronBackward), ui.Icon(ui.IconChevronForward)),
		iconPair("Mirrored per icon", ui.Icon(ui.IconChevronLeft).MirrorInRightToLeft(), ui.Icon(ui.IconChevronRight).MirrorInRightToLeft()),
	)
	return ui.Div().ID("visuals").Column().Gap(20).Child(icons).
		Child(ui.Div().Row().Gap(24).Padding(8).
			Child(card("Small", "Offset Y: 1, Blur: 2", func(d *ui.DivElement) *ui.DivElement {
				return d.Shadow(ui.BoxShadow{Offset: ui.Point{Y: 1}, Blur: 2, Color: ui.RGBA(0x000000, 0.12)})
			})).
			Child(card("Medium", "Offset Y: 4, Blur: 12", func(d *ui.DivElement) *ui.DivElement {
				return d.Shadow(ui.BoxShadow{Offset: ui.Point{Y: 4}, Blur: 12, Color: ui.RGBA(0x000000, 0.16)})
			})).
			Child(card("Large", "Offset Y: 12, Blur: 32", func(d *ui.DivElement) *ui.DivElement {
				return d.Shadow(ui.BoxShadow{Offset: ui.Point{Y: 12}, Blur: 32, Color: ui.RGBA(0x000000, 0.22)})
			}))).
		Child(ui.Div().Row().Gap(16).AlignItems(ui.Center).
			Child(ui.Image(p.avatar).Size(64).Radius(32).Label("Round avatar")).
			Child(ui.Image(p.avatar).Size(64).Radius(12).Label("Rounded image")).
			Child(ui.Image(p.avatar).Height(64).Label("Square image")).
			Child(ui.Div().Size(64).Radius(32).OverflowHidden().Border(2, th.Accent).
				Child(ui.Div().Size(64).Background(th.Accent).Child(ui.Text("clip").TextColor(ui.White))))).
		Child(ui.Div().Row().Gap(12).AlignItems(ui.Center).
			Child(ui.Text("Size:")).
			Child(ui.SelectStrings("size", p.sizes).SelectedKey(p.sizes[p.size]).Width(160).OnSelect(func(cx *ui.Cx, _ string, item string) {
				if i := slices.Index(p.sizes, item); i >= 0 {
					p.size = i
				}
			})).
			Child(ui.Button("help", "Hover for help").Tooltip(fmt.Sprintf("You chose %s.", p.sizes[p.size]))).
			Child(view).Child(more)).
		Child(area).
		Child(ui.Text(status).ID("status")).
		Child(ui.Embed(p.images))
}

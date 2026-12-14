// The WebView gallery demonstrates a local page inside a scroll container.
package main

import (
	_ "embed"
	"fmt"
	"log"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"github.com/linuxsong/ambi/ui"
)

//go:embed page.html
var page string

const pageID = "webview/scroll/page"

type gallery struct {
	address string
	status  string
	show    string
	seq     int
}

func (g *gallery) toggle(name string) {
	if g.show == name {
		g.show = ""
	} else {
		g.show = name
	}
}

func (g *gallery) allowNavigation(address string) bool { return address == g.address }

func (g *gallery) onMessage(_ *ui.Cx, m ui.WebMessage) {
	g.status = fmt.Sprintf("Page → Go: %s (%s)", m.Data, m.Origin)
}

func (g *gallery) Render(*ui.Cx) ui.Element {
	web := ui.WebView("page").WidthPercent(100).Height(340).Shrink(0).Label("Offline WebKit page").
		URL(g.address).AllowNavigation(g.allowNavigation).
		OnLoad(func(_ *ui.Cx, event ui.WebLoad) {
			if event.Err != nil {
				g.status = event.Err.Error()
			} else {
				g.status = "Local page loaded"
			}
		}).
		OnMessage(g.onMessage)
	header := ui.Div().WidthPercent(100).Column().Gap(5).
		Child(ui.Text("WebView gallery").WidthPercent(100).TextRole(ui.TextRoleDisplay)).
		Child(ui.Text("An offline WebKit page inside a native window.").WidthPercent(100).FontSize(13))
	toolbar := ui.Div().ID("controls").Row().Gap(8).
		Child(ui.Button("send", "Send to page").OnClick(func(cx *ui.Cx) {
			g.seq++
			cx.WebView(pageID).PostMessage(fmt.Sprintf("Message %d from Go", g.seq))
		})).
		Child(ui.Button("menu", "Menu").OnClick(func(*ui.Cx) { g.toggle("menu") })).
		Child(ui.Button("tooltip", "Tooltip").OnClick(func(*ui.Cx) { g.toggle("tooltip") })).
		Child(ui.Button("modal", "Modal").OnClick(func(*ui.Cx) { g.toggle("modal") })).
		Child(ui.Button("toast", "Toast").OnClick(func(cx *ui.Cx) {
			cx.Toast(ui.Toast{Text: "This notification is drawn by ambi. It overlaps the embedded page at the bottom of the window without changing or navigating the page."})
		})).
		Child(ui.Div().ID("drag").Label("Drag over page").PaddingX(10).PaddingY(6).
			Radius(5).Background(ui.RGB(0x315d78)).Draggable("gallery-chip").
			Child(ui.Text("Drag over page").TextColor(ui.RGB(0xffffff))))
	content := ui.Div().ID("scroll").Column().Grow(1).Padding(12).Gap(12).OverflowYScroll().
		Background(ui.RGB(0xeaf0f5)).
		Child(ui.Text("Scroll the outer panel to clip the page.").WidthPercent(100).FontSize(13)).
		Child(web).
		Child(ui.Text("This panel continues below the embedded page.").WidthPercent(100).FontSize(13)).
		Child(ui.Div().Height(90).Shrink(0))
	root := ui.Div().ID("webview").Column().Gap(12).Padding(18).
		Child(header).Child(toolbar).Child(content).
		Child(ui.Div().Row().AlignItems(ui.Center).Gap(12).
			Child(ui.Button("after", "After the page").OnClick(func(*ui.Cx) { g.status = "Focus is back in ambi" })).
			Child(ui.Text(g.status).ID("status").Grow(1).FontSize(13).MaxLines(1)))
	switch g.show {
	case "menu":
		root.Child(ui.Anchored(ui.Div().ID("menu-panel").Column().Width(180).Padding(10).Gap(6).
			Background(ui.RGB(0xf3f6f8)).Radius(8).
			Child(ui.Button("reload", "Reload page").OnClick(func(cx *ui.Cx) {
				g.show = ""
				cx.WebView(pageID).Reload()
			})).
			Child(ui.Button("close", "Close menu").OnClick(func(*ui.Cx) { g.show = "" }))).
			Position(148, 176).OnDismiss(func(*ui.Cx) { g.show = "" }))
	case "tooltip":
		root.Child(ui.Anchored(ui.Div().ID("tip").Padding(10).Radius(6).Background(ui.RGB(0x223547)).
			Child(ui.Text("This tooltip is drawn by ambi.").TextColor(ui.RGB(0xffffff)))).
			Position(228, 198).PassThrough())
	case "modal":
		root.Child(ui.Anchored(ui.Div().ID("dialog").Column().Modal().Width(310).Padding(18).Gap(12).
			Background(ui.RGB(0xf3f6f8)).Radius(8).
			Child(ui.Text("Modal above the page").TextColor(ui.RGB(0x223547)).TextRole(ui.TextRoleHeadline)).
			Child(ui.Button("close", "Close dialog").OnClick(func(*ui.Cx) { g.show = "" }))).
			Position(140, 220).OnDismiss(func(*ui.Cx) { g.show = "" }))
	}
	return root
}

// pageURL converts an absolute path, including a Windows drive or UNC path.
func pageURL(path string) string {
	u := url.URL{Scheme: "file", Path: filepath.ToSlash(path)}
	if rest, ok := strings.CutPrefix(u.Path, "//"); ok {
		host, path, _ := strings.Cut(rest, "/")
		u.Host, u.Path = host, "/"+path
	} else if !strings.HasPrefix(u.Path, "/") {
		u.Path = "/" + u.Path
	}
	return u.String()
}

func main() {
	f, err := os.CreateTemp("", "ambi-webview-*.html")
	if err != nil {
		log.Print(err)
		return
	}
	defer os.Remove(f.Name())
	if _, err := f.WriteString(page); err != nil {
		f.Close()
		log.Print(err)
		return
	}
	if err := f.Close(); err != nil {
		log.Print(err)
		return
	}
	view := &gallery{address: pageURL(f.Name()), status: "Opening local page…"}
	if err := ui.Run(ui.AppOptions{}, func(app *ui.App) {
		app.OpenWindow(ui.WindowOptions{Title: "WebView gallery", Width: 660, Height: 520, MinWidth: 600, MinHeight: 450}, view)
	}); err != nil {
		log.Print(err)
	}
}

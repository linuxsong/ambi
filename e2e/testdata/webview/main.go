package main

import (
	"fmt"
	"log"
	"net/url"
	"os"
	"path/filepath"

	"github.com/linuxsong/ambi/ui"
)

type view struct {
	pages  [2]string
	loaded int
}

func (v *view) Render(*ui.Cx) ui.Element {
	web := func(id, address string) *ui.WebViewElement {
		return ui.WebView(id).Ephemeral().Size(90).AllowNavigation(func(u string) bool { return u == address }).URL(address).
			OnLoad(func(_ *ui.Cx, event ui.WebLoad) {
				if event.Err == nil {
					v.loaded++
				}
			})
	}
	return ui.Div().ID("fixture").Column().Padding(10).Gap(5).
		Child(ui.Text(fmt.Sprintf("loaded: %d", v.loaded)).ID("status")).
		Child(web("public", v.pages[0])).
		Child(ui.Div().ID("private").Private().Child(web("web", v.pages[1])))
}

func main() {
	dir := os.Args[1]
	v := &view{}
	for i, fill := range []string{"#2ba442", "#df20ae"} {
		path := filepath.Join(dir, fmt.Sprintf("web-%d.html", i))
		if err := os.WriteFile(path, []byte("<!doctype html><body style='background:"+fill+"'>"), 0600); err != nil {
			log.Fatal(err)
		}
		v.pages[i] = (&url.URL{Scheme: "file", Path: path}).String()
	}
	if err := ui.Run(ui.AppOptions{}, func(a *ui.App) {
		a.SetAgentCapability(ui.Sensitive)
		a.OpenWindow(ui.WindowOptions{Title: "WebView screenshot test", Width: 240, Height: 240}, v)
	}); err != nil {
		log.Fatal(err)
	}
}

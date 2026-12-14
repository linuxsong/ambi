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
	errs   int
}

func (v *view) Render(*ui.Cx) ui.Element {
	onLoad := func(_ *ui.Cx, ev ui.WebLoad) {
		if ev.Err != nil {
			v.errs++
			return
		}
		v.loaded++
	}
	pubURL := v.pages[0]
	privURL := v.pages[1]

	// Green WebView clipped to a 24px radius inside a bright blue frame, with a
	// self-drawn red overlay card centered directly on top of it (verifying
	// rounded-corner clipping and zero airspace on composited Linux backends).
	stage := ui.Div().ID("stage").Width(180).Height(120).Background(ui.RGB(0x1e40af)).
		Child(ui.WebView("public").Ephemeral().Absolute().Left(0).Top(0).Width(180).Height(120).Radius(24).
			AllowNavigation(func(u string) bool { return u == pubURL }).
			URL(pubURL).
			OnLoad(onLoad)).
		Child(ui.Div().ID("overlay").Absolute().Left(60).Top(35).Width(60).Height(50).Background(ui.RGB(0xdc2626)))

	priv := ui.Div().ID("private").Private().
		Child(ui.WebView("web").Ephemeral().Width(180).Height(60).
			AllowNavigation(func(u string) bool { return u == privURL }).
			URL(privURL).
			OnLoad(onLoad))

	return ui.Div().ID("fixture").Column().Padding(10).Gap(8).
		Child(ui.Text(fmt.Sprintf("loaded:%d err:%d", v.loaded, v.errs)).ID("status")).
		Child(stage).
		Child(priv)
}

func main() {
	dir := os.Args[1]
	v := &view{}
	for i, fill := range []string{"#2ba442", "#df20ae"} {
		path := filepath.Join(dir, fmt.Sprintf("web-%d.html", i))
		html := "<!doctype html><html style='margin:0;padding:0;background:" + fill + "'><body style='margin:0;padding:0;width:100vw;height:100vh;background:" + fill + "'></body></html>"
		if err := os.WriteFile(path, []byte(html), 0600); err != nil {
			log.Fatal(err)
		}
		v.pages[i] = (&url.URL{Scheme: "file", Path: path}).String()
	}
	if err := ui.Run(ui.AppOptions{}, func(a *ui.App) {
		a.SetAgentCapability(ui.Sensitive)
		a.OpenWindow(ui.WindowOptions{Title: "WebView composited Linux test", Width: 260, Height: 260}, v)
	}); err != nil {
		log.Fatal(err)
	}
}

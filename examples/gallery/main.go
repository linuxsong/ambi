// Gallery shows every ambi control and layout feature on one screen.
package main

import (
	"flag"
	"fmt"
	"log/slog"
	"os"

	"github.com/linuxsong/ambi/ui"
)

func main() {
	accessibilityTitle := flag.String("accessibility-title", "", "open the Accessibility page in a standalone window with this title")
	flag.Parse()
	gallery := NewGallery()
	diagnostics := &displayLog{Handler: slog.DiscardHandler, page: gallery.display}
	slog.SetDefault(slog.New(slog.NewMultiHandler(slog.NewTextHandler(os.Stderr, nil), diagnostics)))
	err := ui.Run(ui.AppOptions{}, func(app *ui.App) {
		configureGalleryAppearance(app)
		options := ui.WindowOptions{Title: "ambi Gallery", Width: 920, Height: 680, MinWidth: 640, MinHeight: 420}
		var view ui.View = gallery
		if *accessibilityTitle != "" {
			options.Title = *accessibilityTitle
			view = newAccessibilityPage()
			rename := ui.NewActionOf[string]("gallery.rename-window", ui.Interact)
			app.On(rename.Handle(func(cx *ui.Cx, title string) error {
				cx.Window().SetTitle(title)
				return nil
			}))
		}
		app.OpenWindow(options, view)
	})
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

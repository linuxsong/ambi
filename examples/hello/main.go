package main

import (
	"fmt"
	"os"

	"github.com/linuxsong/ambi/core"
)

func helloRoot() core.Element {
	return core.Div().
		Style(core.NewStyle().AlignItems(core.Center).JustifyContent(core.Center).Build()).
		Child(core.Text("Hello, World!").ID("hello"))
}

func main() {
	err := core.Run(core.AppOptions{}, func(app *core.App) error {
		quit := core.NewAction("hello.quit", core.Mutate)
		app.RegisterActions(quit)
		app.On(quit.Handle(func(*core.Cx) error {
			app.Quit()
			return nil
		}))
		_, err := app.OpenWindow(core.WindowOptions{
			Title:  "Hello",
			Width:  360,
			Height: 240,
		}, helloRoot())
		return err
	})
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

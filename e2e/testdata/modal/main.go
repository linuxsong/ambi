// Command modal is an e2e fixture exercising multi-window ownership, native
// macOS sheets, window/application modality, utility panels, and parented file
// panels under real rendering.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"os"
	"strings"
	"sync"

	"github.com/linuxsong/ambi/ui"
)

type docView struct {
	prefix string
	count  int
	text   string
}

func (v *docView) Render(*ui.Cx) ui.Element {
	return ui.Div().ID(v.prefix).Column().Padding(12).Gap(8).
		Child(ui.Text(fmt.Sprintf("count:%d text:%s", v.count, v.text)).ID("status")).
		Child(ui.TextField("input", v.text).OnChange(func(_ *ui.Cx, s string) { v.text = s }).Width(220)).
		Child(ui.Button("bump", "Bump").OnClick(func(*ui.Cx) { v.count++ }))
}

type primaryView struct {
	docView
	onOpenSheet    func()
	onOpenAppModal func()
	onOpenChild    func()
	onOpenUtility  func()
}

func (v *primaryView) Render(*ui.Cx) ui.Element {
	return ui.Div().ID(v.prefix).Column().Padding(12).Gap(8).
		Child(ui.Text(fmt.Sprintf("count:%d text:%s", v.count, v.text)).ID("status")).
		Child(ui.TextField("input", v.text).OnChange(func(_ *ui.Cx, s string) { v.text = s }).Width(220)).
		Child(ui.Button("bump", "Bump 1").OnClick(func(*ui.Cx) { v.count++ })).
		Child(ui.Div().Row().Gap(6).
			Child(ui.Button("open-sheet", "Open Sheet").OnClick(func(*ui.Cx) { v.onOpenSheet() })).
			Child(ui.Button("open-app-modal", "Open App Modal").OnClick(func(*ui.Cx) { v.onOpenAppModal() })).
			Child(ui.Button("open-child", "Open Child").OnClick(func(*ui.Cx) { v.onOpenChild() })).
			Child(ui.Button("open-utility", "Open Utility").OnClick(func(*ui.Cx) { v.onOpenUtility() })))
}

type dialogView struct {
	prefix string
	label  string
	input  string
}

func (v *dialogView) Render(*ui.Cx) ui.Element {
	return ui.Div().ID(v.prefix).Column().Padding(12).Gap(8).
		Child(ui.Text(v.label).ID("status")).
		Child(ui.TextField("input", v.input).OnChange(func(_ *ui.Cx, s string) { v.input = s }).Width(180)).
		Child(ui.Button("close", "Close").OnClick(func(cx *ui.Cx) { cx.Window().Close() }))
}

type utilityView struct {
	open1               ui.Value[string]
	save2               ui.Value[string]
	onOpenPanels        func()
	onCancelPanels      func()
	onHideW1            func()
	onShowW1            func()
	onCloseW1           func()
	onCloseW2           func()
	onOpenHiddenPair    func()
	onActivateHiddenSht func()
	onActivateHiddenDoc func()
	onCloseHiddenDoc    func()
}

func (v *utilityView) Render(cx *ui.Cx) ui.Element {
	return ui.Div().ID("util").Column().Padding(10).Gap(6).
		Child(ui.Text(fmt.Sprintf("open1:%s save2:%s", v.open1.Get(cx), v.save2.Get(cx))).ID("status")).
		Child(ui.Button("open-panels", "Open Panels").OnClick(func(*ui.Cx) { v.onOpenPanels() })).
		Child(ui.Button("cancel-panels", "Cancel Panels").OnClick(func(*ui.Cx) { v.onCancelPanels() })).
		Child(ui.Button("hide-w1", "Hide W1").OnClick(func(*ui.Cx) { v.onHideW1() })).
		Child(ui.Button("show-w1", "Show W1").OnClick(func(*ui.Cx) { v.onShowW1() })).
		Child(ui.Button("open-hidden-pair", "Open Hidden Pair").OnClick(func(*ui.Cx) { v.onOpenHiddenPair() })).
		Child(ui.Button("activate-hidden-sheet", "Activate Hidden Sheet").OnClick(func(*ui.Cx) { v.onActivateHiddenSht() })).
		Child(ui.Button("activate-hidden-doc", "Activate Hidden Doc").OnClick(func(*ui.Cx) { v.onActivateHiddenDoc() })).
		Child(ui.Button("close-hidden-doc", "Close Hidden Doc").OnClick(func(*ui.Cx) { v.onCloseHiddenDoc() })).
		Child(ui.Button("close-w1", "Close W1").OnClick(func(*ui.Cx) { v.onCloseW1() })).
		Child(ui.Button("close-w2", "Close W2").OnClick(func(*ui.Cx) { v.onCloseW2() }))
}

func main() {
	markerPath := flag.String("marker", "", "optional file recording window close order and quit")
	flag.Parse()

	var logMu sync.Mutex
	var events []string
	record := func(ev string) {
		logMu.Lock()
		events = append(events, ev)
		logMu.Unlock()
	}

	flushMarker := func() {
		if *markerPath == "" {
			return
		}
		logMu.Lock()
		data := strings.Join(events, "\n") + "\n"
		logMu.Unlock()
		if writeErr := os.WriteFile(*markerPath, []byte(data), 0o600); writeErr != nil {
			log.Print(writeErr)
		}
	}

	err := ui.Run(ui.AppOptions{}, func(app *ui.App) {
		var w1, w2 *ui.Window
		var cancel1, cancel2 context.CancelFunc

		v1 := &primaryView{docView: docView{prefix: "w1"}}
		v2 := &docView{prefix: "w2"}
		utilV := &utilityView{}
		utilV.open1.Set("idle")
		utilV.save2.Set("idle")

		v1.onOpenSheet = func() {
			sv := &dialogView{prefix: "sheet", label: "Sheet Body"}
			app.OpenWindow(ui.WindowOptions{
				Title:    "Doc 1 Sheet",
				Width:    320,
				Height:   180,
				Parent:   w1,
				Kind:     ui.WindowKindDialog,
				Modal:    ui.WindowModalityWindow,
				OnClosed: func() { record("closed:sheet") },
			}, sv)
		}
		v1.onOpenAppModal = func() {
			av := &dialogView{prefix: "appmodal", label: "App Modal Body"}
			app.OpenWindow(ui.WindowOptions{
				Title:    "App Modal",
				Width:    300,
				Height:   170,
				Kind:     ui.WindowKindDialog,
				Modal:    ui.WindowModalityApplication,
				OnClosed: func() { record("closed:app-modal") },
			}, av)
		}
		v1.onOpenChild = func() {
			cv := &dialogView{prefix: "child", label: "Child Body"}
			app.OpenWindow(ui.WindowOptions{
				Title:    "Doc 1 Child",
				Width:    280,
				Height:   160,
				Parent:   w1,
				Kind:     ui.WindowKindDialog,
				Modal:    ui.WindowModalityNone,
				OnClosed: func() { record("closed:child") },
			}, cv)
		}
		v1.onOpenUtility = func() {
			app.OpenWindow(ui.WindowOptions{
				Title:    "Floating Utility",
				Width:    260,
				Height:   280,
				Kind:     ui.WindowKindUtility,
				OnClosed: func() { record("closed:utility") },
			}, utilV)
		}

		utilV.onOpenPanels = func() {
			if cancel1 != nil {
				cancel1()
			}
			if cancel2 != nil {
				cancel2()
			}
			var c1, c2 context.Context
			c1, cancel1 = context.WithCancel(context.Background())
			c2, cancel2 = context.WithCancel(context.Background())
			utilV.open1.Set("open")
			utilV.save2.Set("open")
			formatErr := func(err error) string {
				if errors.Is(err, ui.ErrCanceled) {
					return "err:canceled"
				}
				return "err:" + err.Error()
			}
			app.OpenFiles(c1, ui.OpenFileOptions{Parent: w1, Title: "W1 Open"}, func(_ []ui.FileHandle, err error) {
				if err != nil {
					utilV.open1.Set(formatErr(err))
				} else {
					utilV.open1.Set("done")
				}
			})
			app.SaveFile(c2, ui.SaveFileOptions{Parent: w2, Title: "W2 Save", Name: "doc2.txt"}, func(_ ui.FileHandle, err error) {
				if err != nil {
					utilV.save2.Set(formatErr(err))
				} else {
					utilV.save2.Set("done")
				}
			})
		}
		utilV.onCancelPanels = func() {
			if cancel1 != nil {
				cancel1()
				cancel1 = nil
			}
			if cancel2 != nil {
				cancel2()
				cancel2 = nil
			}
		}
		utilV.onHideW1 = func() { w1.Hide() }
		utilV.onShowW1 = func() { w1.Activate() }
		utilV.onCloseW1 = func() { w1.Close() }
		utilV.onCloseW2 = func() { w2.Close() }

		var hiddenDoc, hiddenSheet *ui.Window
		utilV.onOpenHiddenPair = func() {
			hv := &docView{prefix: "hdoc"}
			hiddenDoc = app.OpenWindow(ui.WindowOptions{
				Title:  "Hidden Doc",
				Width:  360,
				Height: 240,
				Hidden: true,
			}, hv)
			sv := &dialogView{prefix: "hsheet", label: "Deferred Sheet"}
			hiddenSheet = app.OpenWindow(ui.WindowOptions{
				Title:  "Hidden Doc Sheet",
				Width:  260,
				Height: 150,
				Parent: hiddenDoc,
				Kind:   ui.WindowKindDialog,
				Modal:  ui.WindowModalityWindow,
			}, sv)
		}
		utilV.onActivateHiddenSht = func() {
			if hiddenSheet != nil {
				hiddenSheet.Activate()
			}
		}
		utilV.onActivateHiddenDoc = func() {
			if hiddenDoc != nil {
				hiddenDoc.Activate()
			}
		}
		utilV.onCloseHiddenDoc = func() {
			if hiddenDoc != nil {
				hiddenDoc.Close()
				hiddenDoc = nil
				hiddenSheet = nil
			}
		}

		w1 = app.OpenWindow(ui.WindowOptions{
			Title:    "Doc 1",
			Width:    520,
			Height:   340,
			OnClosed: func() { record("closed:w1") },
		}, v1)
		w2 = app.OpenWindow(ui.WindowOptions{
			Title:    "Doc 2",
			Width:    440,
			Height:   300,
			OnClosed: func() { record("closed:w2") },
		}, v2)

		app.OnQuit(func() {
			record("quit")
			flushMarker()
		})
	})
	if err != nil {
		log.Fatal(err)
	}
	flushMarker()
}

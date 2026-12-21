package main

import (
	"fmt"

	"github.com/linuxsong/ambi/ui"
)

// displayPage hosts interactive display, input, cursor, and clipboard diagnostics.
type displayPage struct {
	wheel *ui.WheelEvent

	zoom                         float32
	first, second, lines, secure string
	clipboardStatus              string
	clipboardFormats             ui.DataFormat
	activationTarget             *ui.Window
}

func (p *displayPage) Render(cx *ui.Cx) ui.Element {
	scale := fmt.Sprintf("%g×", cx.WindowScale())
	event := "Scroll here with a mouse wheel or trackpad."
	if e := p.wheel; e != nil {
		event = fmt.Sprintf("Precise = %t   ΔX = %.2f   ΔY = %.2f", e.Precise, e.DeltaX, e.DeltaY)
	}
	if p.zoom == 0 {
		p.zoom = 1
	}
	return ui.Div().ID("display").Column().Gap(12).
		Child(ui.Text("Surface scale: " + scale).ID("scale")).
		Child(ui.Div().ID("wheel-pad").Height(128).Padding(16).Background(cx.Theme().Surface).
			OnWheel(func(_ *ui.Cx, e ui.WheelEvent) bool {
				p.wheel = &e
				if e.Zoom > 0 && e.Zoom != 1 {
					p.zoom *= e.Zoom
				}
				return true
			}).
			Child(ui.Text(event).ID("event")).
			Child(ui.Text(fmt.Sprintf("Pinch scale: %.3f×", p.zoom)).ID("pinch"))).
		Child(ui.Button("activate", "Activate test window").OnClick(p.activateWindow)).
		Child(p.clipboardControls()).
		Child(p.cursorControls(cx)).
		Child(ui.TextField("ime-first", p.first).OnChange(func(_ *ui.Cx, s string) { p.first = s }).Placeholder("First input method field")).
		Child(ui.TextField("ime-second", p.second).OnChange(func(_ *ui.Cx, s string) { p.second = s }).Placeholder("Second input method field")).
		Child(ui.TextArea("ime-lines", p.lines).OnChange(func(_ *ui.Cx, s string) { p.lines = s }).Rows(3).Placeholder("Multiline input method field")).
		Child(ui.TextField("ime-password", p.secure).OnChange(func(_ *ui.Cx, s string) { p.secure = s }).Secure().Placeholder("Password field"))
}

func (p *displayPage) activateWindow(cx *ui.Cx) {
	if p.activationTarget == nil {
		p.activationTarget = cx.App().OpenWindow(ui.WindowOptions{
			Title: "Wayland activation target", Width: 360, Height: 160, Hidden: true,
			Parent:   cx.Window(),
			OnClosed: func() { p.activationTarget = nil },
		}, activationExample{})
	}
	if p.activationTarget != nil {
		p.activationTarget.Activate()
	}
}

type activationExample struct{}

func (activationExample) Render(cx *ui.Cx) ui.Element {
	return ui.Div().Padding(20).Child(ui.Button("hide", "Hide test window").OnClick(func(cx *ui.Cx) {
		cx.Window().Hide()
	}))
}

func (p *displayPage) cursorControls(cx *ui.Cx) ui.Element {
	row := ui.Div().ID("cursor-check").Row().Gap(5)
	for _, check := range []struct {
		id, label string
		cursor    ui.Cursor
	}{
		{"default", "Default", ui.CursorDefault},
		{"pointer", "Pointer", ui.CursorPointer},
		{"text", "Text", ui.CursorText},
		{"horizontal", "EW resize", ui.CursorResizeEW},
		{"vertical", "NS resize", ui.CursorResizeNS},
		{"grab", "Grab", ui.CursorGrab},
		{"grabbing", "Grabbing", ui.CursorGrabbing},
	} {
		row.Child(ui.Div().ID(check.id).Cursor(check.cursor).Padding(6).Background(cx.Theme().Surface).Child(ui.Text(check.label)))
	}
	return ui.Div().Column().Gap(6).Child(row).
		Child(ui.Text("Move over the window's edges and corners to check resize cursors."))
}

func (p *displayPage) clipboardControls() ui.Element {
	copyContent := func(cx *ui.Cx, content ui.DataPackage) {
		p.clipboardStatus = "Copied"
		if err := cx.App().WriteClipboard(content); err != nil {
			p.clipboardStatus = err.Error()
		}
		p.clipboardFormats = cx.App().ClipboardFormats()
	}
	return ui.Div().ID("clipboard-check").Column().Gap(6).
		Child(ui.Div().Row().Gap(8).
			Child(ui.Button("copy", "Copy text and image").OnClick(func(cx *ui.Cx) {
				copyContent(cx, ui.DataPackage{Text: "Gallery clipboard 中文", Image: gradient(64)})
			})).
			Child(ui.Button("sensitive", "Copy marked text").OnClick(func(cx *ui.Cx) {
				copyContent(cx, ui.DataPackage{Text: "Gallery clipboard sample", Sensitive: true})
			})).
			Child(ui.Button("read", "Read clipboard").OnClick(func(cx *ui.Cx) {
				h := cx.Handle()
				p.clipboardFormats = cx.App().ClipboardFormats()
				cx.App().ReadClipboard(cx.WindowContext(), ui.DataFormatText|ui.DataFormatImage, func(c ui.DataPackage, err error) {
					h.Update(func(*ui.Cx) { p.clipboardStatus = pasteSummary(c, err) })
				})
			})).
			Child(ui.Button("clear", "Clear").OnClick(func(cx *ui.Cx) {
				copyContent(cx, ui.DataPackage{})
				if p.clipboardStatus == "Copied" {
					p.clipboardStatus = "Cleared"
				}
			}))).
		Child(ui.Text(fmt.Sprintf("Clipboard formats: text=%t, image=%t   %s",
			p.clipboardFormats&ui.DataFormatText != 0, p.clipboardFormats&ui.DataFormatImage != 0, p.clipboardStatus)).ID("status"))
}

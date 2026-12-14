package ui

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/text"
)

type menuWebFocusPlatform struct {
	appMenu    bool
	nativeBar  bool
	onSelect   func(string)
	lastWindow *menuWebFocusWindow
}

func (p *menuWebFocusPlatform) Run(func()) error { return nil }
func (p *menuWebFocusPlatform) Quit()            {}
func (p *menuWebFocusPlatform) Post(fn func())   { fn() }
func (p *menuWebFocusPlatform) DoubleClickInterval() time.Duration {
	return platform.DefaultDoubleClickInterval
}
func (p *menuWebFocusPlatform) ReadClipboard() (string, bool) { return "", false }
func (p *menuWebFocusPlatform) WriteClipboard(string)         {}
func (p *menuWebFocusPlatform) OpenFiles(context.Context, platform.OpenOptions, func([]string, error)) {
}
func (p *menuWebFocusPlatform) SaveFile(context.Context, platform.SaveOptions, func(string, error)) {}
func (p *menuWebFocusPlatform) SetMenus(_ []platform.Menu, onSelect func(string)) {
	p.onSelect = onSelect
}
func (p *menuWebFocusPlatform) MotionMode(bool) platform.MotionMode { return platform.MotionInstant }
func (p *menuWebFocusPlatform) DarkAppearance() bool                { return false }
func (p *menuWebFocusPlatform) WatchAppearance(func())              {}
func (p *menuWebFocusPlatform) SetAppHandler(platform.AppHandler)   {}
func (p *menuWebFocusPlatform) HasApplicationMenu() bool            { return p.appMenu }

func (p *menuWebFocusPlatform) NewWindow(_ platform.WindowOptions, _ platform.Handler) (platform.Window, error) {
	w := &menuWebFocusWindow{nativeBar: p.nativeBar}
	p.lastWindow = w
	return w, nil
}

type menuWebFocusWindow struct {
	fakeWindow
	nativeBar bool
	syncs     [][]platform.HostSpec
	frames    int
}

func (w *menuWebFocusWindow) HasNativeMenuBar() bool                { return w.nativeBar }
func (w *menuWebFocusWindow) SupportsHost(k platform.HostKind) bool { return k == platform.HostWebView }
func (w *menuWebFocusWindow) RequestFrame()                         { w.frames++ }
func (w *menuWebFocusWindow) SyncHosts(specs []platform.HostSpec) {
	w.syncs = append(w.syncs, slices.Clone(specs))
}

func TestNativeMenuImmediateWebViewHostSync(t *testing.T) {
	focusFieldAct := NewAction("test.menu.focus_field", Interact)
	noopAct := NewAction("test.menu.noop", Interact)
	failFocusAct := NewAction("test.menu.fail_focus", Interact)
	modalBlockAct := NewAction("test.menu.modal_block", Interact)

	setup := func(appMenu, nativeBar bool) (*App, *menuWebFocusPlatform, *windowRuntime, *menuWebFocusWindow, *platformHandler) {
		fonts, err := text.NewFontSystem(text.Options{})
		if err != nil {
			t.Fatal(err)
		}
		plat := &menuWebFocusPlatform{appMenu: appMenu, nativeBar: nativeBar}
		app := newApp(plat, fonts)
		app.SetQuitOnLastWindowClosed(false)
		var w *windowRuntime
		app.OnError(func(err error) {
			if err.Error() != "switch focus in OnError" {
				t.Errorf("unexpected App error: %v", err)
			}
			if w != nil {
				w.setFocus("root/field", false)
			}
		})
		win := app.OpenWindow(WindowOptions{Title: "WebView Menu Sync", Width: 400, Height: 300}, newView(func(cx *Cx) Element {
			return Div().ID("root").Column().Size(400).
				On(focusFieldAct.Handle(func(cx *Cx) error {
					cx.Focus("root/field")
					return nil
				})).
				On(noopAct.Handle(func(*Cx) error {
					return nil
				})).
				On(failFocusAct.Handle(func(*Cx) error {
					return errors.New("switch focus in OnError")
				})).
				On(modalBlockAct.Handle(func(*Cx) error {
					w.modalFilePanels = 1
					w.app.ownedModalFilePanels = 1
					return nil
				})).
				Child(TextField("field", "hello").Width(200).Height(32)).
				Child(WebView("web").Width(200).Height(160))
		}))
		w = win.rt
		w.produceFrame(true)
		pw := plat.lastWindow
		if len(w.lastHosts) != 1 || w.lastHosts[0].ID != "root/web" || w.lastHosts[0].Focus {
			t.Fatalf("initial lastHosts = %+v, want single unfocused root/web", w.lastHosts)
		}
		err = app.SetMenus(Menu{
			Title: "File",
			Items: []MenuItem{
				{Title: "FocusField", Action: focusFieldAct},
				{Title: "Noop", Action: noopAct},
				{Title: "FailFocus", Action: failFocusAct},
				{Title: "Copy", Role: MenuItemRoleCopy},
				{Title: "ModalBlock", Action: modalBlockAct},
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		return app, plat, w, pw, (*platformHandler)(w)
	}

	focusWebByClick := func(w *windowRuntime, pw *menuWebFocusWindow, ph *platformHandler) {
		t.Helper()
		ph.HostEvent("root/web", platform.WebViewEvent{Kind: platform.WebViewEventFocusIn})
		if w.focus != "root/web" {
			t.Fatalf("w.focus = %q, want root/web", w.focus)
		}
		// Simulate click focus where lastHosts still carries Focus: false.
		w.lastHosts[0].Focus = false
		pw.syncs = nil
		pw.frames = 0
	}

	// 1. Command calling Cx.Focus moves focus from clicked WebView to drawn TextField.
	_, plat, w, pw, ph := setup(false, true)
	focusWebByClick(w, pw, ph)
	plat.onSelect("m0.0")
	if len(pw.syncs) != 2 || !pw.syncs[0][0].Focus || pw.syncs[1][0].Focus {
		t.Fatalf("Cx.Focus command SyncHosts sequence = %+v, want [Focus:true, Focus:false]", pw.syncs)
	}
	if w.focus != "root/field" {
		t.Fatalf("w.focus after Cx.Focus command = %q, want root/field", w.focus)
	}

	// 2. Synchronous OnError handler changing w.focus publishes focus-out immediately.
	focusWebByClick(w, pw, ph)
	plat.onSelect("m0.2")
	if len(pw.syncs) != 2 || !pw.syncs[0][0].Focus || pw.syncs[1][0].Focus {
		t.Fatalf("OnError focus change SyncHosts sequence = %+v, want [Focus:true, Focus:false]", pw.syncs)
	}

	// 3. No-op command publishes true old focus once without requesting a new frame.
	focusWebByClick(w, pw, ph)
	rendersBefore := w.rebuiltViews
	plat.onSelect("m0.1")
	if pw.frames != 0 || w.rebuiltViews != rendersBefore {
		t.Fatalf("no-op menu command triggered extra frame: frames=%d renders=%d->%d",
			pw.frames, rendersBefore, w.rebuiltViews)
	}
	if len(pw.syncs) != 1 || !pw.syncs[0][0].Focus {
		t.Fatalf("no-op command SyncHosts = %+v, want single Focus:true publish", pw.syncs)
	}
	// Repeat no-op when lastHosts already reflects Focus: true -> zero SyncHosts, zero frames, and zero hostSyncEpoch churn.
	pw.syncs = nil
	epochBefore := w.hostSyncEpoch
	plat.onSelect("m0.1")
	if len(pw.syncs) != 0 || pw.frames != 0 || w.hostSyncEpoch != epochBefore {
		t.Fatalf("second no-op command had syncs=%d frames=%d epoch=%d->%d, want 0/0/unchanged",
			len(pw.syncs), pw.frames, epochBefore, w.hostSyncEpoch)
	}

	// 4. Edit role branch publishes unpublished WebView focus before running role.
	focusWebByClick(w, pw, ph)
	plat.onSelect("m0.3")
	if len(pw.syncs) != 1 || !pw.syncs[0][0].Focus || pw.frames != 0 {
		t.Fatalf("edit role SyncHosts = %+v, frames=%d, want single Focus:true and 0 frames", pw.syncs, pw.frames)
	}

	// 5. Background Post moves focus away from WebView while lastHosts still has Focus: true,
	// then a no-op menu item dispatches -> immediate SyncHosts pushes Focus: false without waiting for a frame.
	focusWebByClick(w, pw, ph)
	w.lastHosts[0].Focus = true
	w.setFocus("root/field", false)
	pw.syncs = nil
	pw.frames = 0
	plat.onSelect("m0.1")
	if len(pw.syncs) != 1 || pw.syncs[0][0].Focus || pw.frames != 0 {
		t.Fatalf("drifted Focus:true + no-op command SyncHosts = %+v, frames=%d, want single Focus:false and 0 frames",
			pw.syncs, pw.frames)
	}

	// 6. Menu action inducing modal block without changing w.focus immediately pushes Disabled:true, Focus:false.
	focusWebByClick(w, pw, ph)
	w.lastHosts[0].Focus = true
	pw.syncs = nil
	pw.frames = 0
	plat.onSelect("m0.4")
	if len(pw.syncs) != 1 || pw.syncs[0][0].Focus || !pw.syncs[0][0].Disabled {
		t.Fatalf("modal-block menu action SyncHosts = %+v, want [Disabled:true Focus:false]", pw.syncs)
	}
	w.modalFilePanels = 0
	w.app.ownedModalFilePanels = 0

	// 7. ApplicationMenuHost (macOS) and NoMenuBar windows skip Windows immediate SyncHosts.
	for _, tc := range []struct {
		name               string
		appMenu, nativeBar bool
	}{
		{"macOS", true, true},
		{"noNativeMenuBar", false, false},
	} {
		_, p2, w2, pw2, ph2 := setup(tc.appMenu, tc.nativeBar)
		focusWebByClick(w2, pw2, ph2)
		p2.onSelect("m0.0")
		if len(pw2.syncs) != 0 {
			t.Fatalf("%s unexpectedly ran extra SyncHosts: %+v", tc.name, pw2.syncs)
		}
	}
}

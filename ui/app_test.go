package ui

import "testing"

func TestWindowActivateBlursEditorAndTitleBar(t *testing.T) {
	var value string
	h := NewHeadless(newView(func(*Cx) Element {
		return Div().Column().Padding(40).Child(Editor("q", value).Width(280).
			OnChange(func(_ *Cx, s string) { value = s }).
			Complete(wordCompleter("AND", "AS")))
	}), HeadlessOptions{Width: 400, Height: 300, TitleBar: TitleBarOverlay})
	defer h.Close()
	h.SetWindowActive(true)
	h.Focus("q")
	h.Type("a")
	if len(rowsOf(h, "q")) != 2 {
		t.Fatal("completion list did not open")
	}
	h.Run(func(a *App) {
		next := a.OpenWindow(WindowOptions{}, emptyView())
		h.w.titleBar.moveArmed = true
		next.Activate()
		if h.w.titleBar.moveArmed || !next.Active() || h.Window().Active() {
			t.Error("activation did not clear the old window's title bar drag")
		}
	})
	if rowsOf(h, "q") != nil {
		t.Fatal("completion list survived blur")
	}
	noErrors(t, h)
}

func TestWindowActivateTrayPanelAfterWindowModal(t *testing.T) {
	for _, keep := range []bool{false, true} {
		h := headless(t, emptyView())
		h.Run(func(a *App) {
			tr, err := a.NewTray(TrayOptions{Icon: trayIcon(), Panel: &TrayPanelOptions{
				Root: emptyView(), KeepOpenOnDeactivate: keep,
			}})
			if err != nil {
				t.Error(err)
				return
			}
			tr.OpenPanel()
			modal := a.OpenWindow(WindowOptions{Parent: h.Window(), Modal: WindowModalityWindow}, emptyView())
			if !tr.PanelOpen() || !tr.panel.rt.winActive.value || tr.panel.rt.isModalBlocked() {
				t.Error("opening a window-modal dialog interrupted the tray panel")
			}
			modal.Activate()
			if !modal.Active() || tr.panel.rt.winActive.value || tr.PanelOpen() != keep {
				t.Errorf("explicit activation: active=%v open=%v keep=%v", modal.Active(), tr.PanelOpen(), keep)
			}
		})
		noErrors(t, h)
	}
}

func TestWindowActivateReentrantBlur(t *testing.T) {
	for _, action := range []string{"close source", "close target", "hide target", "activate third"} {
		t.Run(action, func(t *testing.T) {
			var target, third *Window
			h := NewHeadless(emptyView(), HeadlessOptions{OnActiveChange: func(cx *Cx) {
				if cx.Window().Active() {
					return
				}
				switch action {
				case "close source":
					cx.Window().Close()
				case "close target":
					target.Close()
				case "hide target":
					target.Hide()
				case "activate third":
					third.Activate()
				}
			}})
			defer h.Close()
			h.SetWindowActive(true)
			h.Run(func(a *App) {
				target = a.OpenWindow(WindowOptions{}, emptyView())
				third = a.OpenWindow(WindowOptions{}, emptyView())
				target.Activate()
				if target.rt.winActive.value != (action == "close source") || third.Active() != (action == "activate third") {
					t.Errorf("after blur: target active=%v third active=%v", target.rt.winActive.value, third.Active())
				}
			})
			noErrors(t, h)
		})
	}
}

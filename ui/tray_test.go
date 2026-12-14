package ui

import (
	"errors"
	"image"
	"slices"
	"strings"
	"testing"

	"github.com/linuxsong/ambi/agent"
	"github.com/linuxsong/ambi/internal/platform"
)

var (
	trayShow   = NewAction("traytest.show", Interact)
	trayQuit   = NewAction("traytest.quit", Mutate)
	trayPick   = NewActionOf[string]("traytest.pick", Interact)
	trayNoHand = NewAction("traytest.nohandler", Interact)
)

func trayIcon() image.Image { return image.NewRGBA(image.Rect(0, 0, 36, 36)) }

func TestTrayValidation(t *testing.T) {
	h := headless(t, emptyView())
	h.Run(func(a *App) {
		if _, err := a.NewTray(TrayOptions{}); err == nil {
			t.Error("NewTray without an icon succeeded")
		}
		if _, err := a.NewTray(TrayOptions{Icon: trayIcon(), Menu: []MenuItem{{Title: "x", OnSelect: func(*Cx) {}}}}); err == nil {
			t.Error("NewTray with OnSelect succeeded")
		}
		dup := []MenuItem{{Title: "a", ID: "x"}, {Title: "b", Items: []MenuItem{{Title: "c", ID: "y"}, {Title: "d", ID: "y"}}}}
		if _, err := a.NewTray(TrayOptions{Icon: trayIcon(), Menu: dup}); err == nil || !strings.Contains(err.Error(), `"item1/y"`) {
			t.Errorf("duplicate submenu IDs: %v", err)
		}
		if _, err := a.NewTray(TrayOptions{Icon: trayIcon(), Menu: []MenuItem{{Title: "Bad", Keys: "bogus-q"}}}); err == nil {
			t.Error("NewTray with invalid Keys succeeded")
		}
		tr, err := a.NewTray(TrayOptions{Icon: trayIcon(), Menu: []MenuItem{
			{Separator: true, Keys: "ignored-sep"},
			{Title: "Parent", Keys: "ignored-parent", Items: []MenuItem{{Title: "ok"}}},
		}})
		if err != nil {
			t.Fatal(err)
		}
		if err := tr.SetMenu([]MenuItem{{Title: "x", OnSelect: func(*Cx) {}}}); err == nil {
			t.Error("SetMenu with OnSelect succeeded")
		}
		if err := tr.SetMenu([]MenuItem{{Title: "Sub", Items: []MenuItem{{Title: "Leaf", Keys: "mod-"}}}}); err == nil {
			t.Error("SetMenu with invalid submenu leaf Keys succeeded")
		}
	})
	if n := len(h.Errors()); n != 6 {
		t.Errorf("reported %d errors, want 6: %v", n, h.Errors())
	}
	if trays := h.Trays(); len(trays) != 1 || trays[0].Menu[1].Items[0].Title != "ok" {
		t.Fatalf("an invalid SetMenu changed the menu: %+v", trays)
	}
}

func TestTrayMenuDispatch(t *testing.T) {
	h := headless(t, emptyView())
	var got []string
	var windows []*Window
	h.Run(func(a *App) {
		a.On(trayShow.Handle(func(cx *Cx) error { got, windows = append(got, "show"), append(windows, cx.Window()); return nil }))
		a.On(trayPick.Handle(func(cx *Cx, v string) error { got = append(got, "pick "+v); return nil }))
		_, err := a.NewTray(TrayOptions{Icon: trayIcon(), Menu: []MenuItem{
			{Title: "Show", Action: trayShow},
			MenuSeparator,
			{Title: "Off", Disabled: true, Action: trayShow},
			MenuCheckboxItem(true, MenuItem{Title: "Pinned", Action: trayPick.With("pinned")}),
			{Title: "More", ID: "more", Items: []MenuItem{{Title: "A", ID: "a", Action: trayPick.With("a")}}},
			{Title: "Orphan", Action: trayNoHand},
		}})
		if err != nil {
			t.Fatal(err)
		}
	})
	h.do(func() { h.Window().Hide() }) // the hidden window still gives the context
	for _, id := range []string{"item0", "item3", "more/a"} {
		if err := h.SelectTrayItem(0, id); err != nil {
			t.Fatal(err)
		}
	}
	if want := []string{"show", "pick pinned", "pick a"}; !slices.Equal(got, want) {
		t.Fatalf("dispatched %v, want %v", got, want)
	}
	if windows[0] != h.Window() {
		t.Error("the handler did not get the window's context")
	}
	for _, id := range []string{"item1", "item2", "more", "nope", "more/b"} {
		if err := h.SelectTrayItem(0, id); err == nil {
			t.Errorf("SelectTrayItem(%q) succeeded", id)
		}
	}
	if err := h.SelectTrayItem(0, "item5"); err != nil {
		t.Fatal(err)
	}
	var nh ErrNoHandler
	if errs := h.Errors(); len(errs) != 1 || !errors.As(errs[0], &nh) {
		t.Fatalf("missing handler not reported: %v", errs)
	}
}

func TestTrayMenuIgnoresStaleAndDisabledSelections(t *testing.T) {
	h := headless(t, emptyView())
	var got []string
	menu := func(value string) []MenuItem {
		return []MenuItem{{Title: "Pick", Action: trayPick.With(value)}}
	}
	h.Run(func(a *App) {
		a.On(trayPick.Handle(func(_ *Cx, v string) error { got = append(got, v); return nil }))
		tr, err := a.NewTray(TrayOptions{Icon: trayIcon(), Menu: menu("old")})
		must(t, err)
		handler := (*trayEvents)(tr)
		handler.MenuOpening()
		old := tr.platMenu[0].ID
		// Only the action changes. A native menu may still return the old ID.
		must(t, tr.SetMenu(menu("new")))
		handler.MenuSelected(old)
		current := tr.platMenu[0].ID
		tr.SetTooltip("updated")
		handler.MenuSelected(current)
		a.SetStrings(Strings{})
		handler.MenuSelected(current)

		handler.MenuOpening()
		current = tr.platMenu[0].ID
		must(t, tr.SetMenu([]MenuItem{
			{Title: "Pick", Disabled: true, Action: trayPick.With("off")},
			{ID: "sub", Disabled: true, Items: []MenuItem{{ID: "leaf", Action: trayPick.With("child")}}},
		}))
		handler.MenuSelected(current)
		handler.MenuSelected(tr.platMenu[0].ID)
		handler.MenuSelected(tr.platMenu[1].Items[0].ID)
		if len(tr.calls) != 0 {
			t.Errorf("disabled tray calls: %v", tr.calls)
		}
	})
	if err := h.SelectTrayItem(0, "sub/leaf"); err == nil {
		t.Error("selected a child of a disabled menu")
	}
	if !slices.Equal(got, []string{"new"}) {
		t.Fatalf("tray actions = %v, want only the current enabled item", got)
	}
	noErrors(t, h)
}

func TestTrayMenuRechecksSelectionAfterPanelClose(t *testing.T) {
	h := headless(t, emptyView())
	calls := 0
	h.Run(func(a *App) {
		a.On(trayShow.Handle(func(*Cx) error { calls++; return nil }))
		menu := []MenuItem{{Title: "Show", Action: trayShow}}
		tr, err := a.NewTray(TrayOptions{Icon: trayIcon(), Menu: menu})
		must(t, err)
		must(t, tr.SetPanel(&TrayPanelOptions{Root: emptyView(), OnOpenChange: func(open bool) {
			if !open {
				must(t, tr.SetMenu(menu))
			}
		}}))
	})
	must(t, h.OpenTrayPanel(0))
	must(t, h.SelectTrayItem(0, "item0"))
	if calls != 0 {
		t.Fatalf("selection survived a menu replacement during panel close: %d calls", calls)
	}
	must(t, h.SelectTrayItem(0, "item0"))
	if calls != 1 {
		t.Fatalf("new menu calls = %d, want 1", calls)
	}
}

func TestTrayMenuRejectsRadioSubmenuPathCollision(t *testing.T) {
	h := headless(t, emptyView())
	calls := 0
	h.Run(func(a *App) {
		a.On(trayShow.Handle(func(*Cx) error { calls++; return nil }))
		tr, err := a.NewTray(TrayOptions{Icon: trayIcon(), Menu: []MenuItem{{Title: "Show", Action: trayShow}}})
		must(t, err)
		original := tr.platMenu[0].ID
		group := MenuRadioGroup("mode", "x").Item("x", MenuItem{ID: "x"}).Action(trayPick)
		sub := MenuItem{ID: "mode", Items: []MenuItem{{ID: "x", Action: trayShow}}}
		for _, items := range [][]MenuItem{{group, sub}, {sub, group}} {
			if err := tr.SetMenu(items); err == nil || !strings.Contains(err.Error(), `"mode/x"`) {
				t.Fatalf("SetMenu collision = %v", err)
			}
		}
		(*trayEvents)(tr).MenuSelected(original)
	})
	must(t, h.SelectTrayItem(0, "item0"))
	if calls != 2 || len(h.Errors()) != 2 {
		t.Fatalf("previous menu calls = %d, errors = %v", calls, h.Errors())
	}
}

func TestTraySetPanelChangesActivation(t *testing.T) {
	p := &fakeTrayOnlyPlatform{}
	app := newApp(p, nil)
	tr, err := app.NewTray(TrayOptions{Icon: trayIcon()})
	must(t, err)
	defer tr.Close()
	if p.trays[0].spec.Activate {
		t.Fatal("menu-only tray requested primary activation")
	}
	must(t, tr.SetPanel(&TrayPanelOptions{Root: emptyView()}))
	if !p.trays[0].spec.Activate {
		t.Fatal("SetPanel failed to request activation")
	}
	must(t, tr.SetPanel(nil))
	if p.trays[0].spec.Activate {
		t.Fatal("SetPanel(nil) did not restore menu-only activation")
	}
}

func TestTrayWithoutWindow(t *testing.T) {
	h := headless(t, emptyView())
	noWindow := false
	h.Run(func(a *App) {
		a.SetQuitOnLastWindowClosed(false)
		a.On(trayShow.Handle(func(cx *Cx) error {
			noWindow = cx.Window() == nil
			a.OpenWindow(WindowOptions{Title: "Main"}, emptyView())
			return nil
		}))
		if _, err := a.NewTray(TrayOptions{Icon: trayIcon(), Menu: []MenuItem{{Title: "Show", Action: trayShow}}}); err != nil {
			t.Fatal(err)
		}
	})
	if !h.RequestClose() {
		t.Fatal("window did not close")
	}
	if err := h.SelectTrayItem(0, "item0"); err != nil {
		t.Fatal(err)
	}
	var windows int
	h.do(func() { windows = len(h.app.windows) })
	if !noWindow || windows != 1 {
		t.Fatalf("handler without window: nil window %v, windows %d", noWindow, windows)
	}
}

func TestTrayActivateAndAvailability(t *testing.T) {
	h := headless(t, emptyView())
	clicks := 0
	var changes []bool
	h.Run(func(a *App) {
		a.OnTrayAvailableChange(func(v bool) { changes = append(changes, v) })
		a.NewTray(TrayOptions{Icon: trayIcon(), OnActivate: func() { clicks++ }})
		a.NewTray(TrayOptions{Icon: trayIcon()})
	})
	if err := h.ActivateTray(0); err != nil || clicks != 1 {
		t.Fatalf("activate: %v, clicks %d", err, clicks)
	}
	if err := h.ActivateTray(1); err == nil {
		t.Error("activated a tray without OnActivate")
	}
	if err := h.ActivateTray(2); err == nil {
		t.Error("activated a missing tray")
	}
	if trays := h.Trays(); !trays[0].HasActivate || trays[1].HasActivate {
		t.Errorf("HasActivate: %+v", trays)
	}
	available := func() (v bool) { h.do(func() { v = h.app.TrayAvailable() }); return }
	if !available() {
		t.Fatal("headless tray not available by default")
	}
	h.SetTrayAvailable(false)
	h.SetTrayAvailable(false)
	if available() {
		t.Fatal("still available")
	}
	h.SetTrayAvailable(true)
	if !slices.Equal(changes, []bool{false, true}) {
		t.Fatalf("changes %v", changes)
	}
}

func TestTrayUpdateAndClose(t *testing.T) {
	h := headless(t, emptyView())
	var tr *Tray
	h.Run(func(a *App) {
		tr, _ = a.NewTray(TrayOptions{Icon: trayIcon(), Title: "a", Tooltip: "b"})
		tr.SetTitle("A")
		tr.SetTooltip("B")
		tr.SetIcon(trayIcon(), true)
		tr.SetIcon(nil, false)
		if err := tr.SetMenu([]MenuItem{{Title: "x"}}); err != nil {
			t.Error(err)
		}
	})
	trays := h.Trays()
	if len(trays) != 1 || trays[0].Title != "A" || trays[0].Tooltip != "B" || !trays[0].Template || len(trays[0].Menu) != 1 {
		t.Fatalf("updated tray %+v", trays)
	}
	if len(h.Errors()) != 1 {
		t.Errorf("SetIcon(nil) not reported: %v", h.Errors())
	}
	h.Run(func(*App) { tr.Close(); tr.Close(); tr.SetTitle("after close") })
	if len(h.Trays()) != 0 {
		t.Fatal("tray not closed")
	}
	h.Run(func(a *App) { a.NewTray(TrayOptions{Icon: trayIcon()}) })
	if !h.RequestQuit() || len(h.Trays()) != 0 {
		t.Fatal("quitting did not close the tray")
	}
}

func TestTrayPlatformMenu(t *testing.T) {
	mustKey := func(spec string) Keystroke {
		t.Helper()
		k, err := ParseKeystroke(spec)
		if err != nil {
			t.Fatal(err)
		}
		return k
	}
	kShow := mustKey("mod-q")
	kPinned := mustKey("mod-shift-z")
	kOff := mustKey("mod-u")
	kSub := mustKey("mod-s")

	app := newApp(nil, nil)
	menu, calls, err := app.trayMenu([]MenuItem{
		{Title: "Show", Keys: "mod-q", Action: trayShow, Role: MenuItemRoleAbout},
		{Separator: true, Keys: "mod-x"},
		{Title: "Off", ID: "off", Keys: "mod-u", Disabled: true},
		MenuCheckboxItem(true, MenuItem{Title: "Pinned", ID: "pinned", Keys: "  Mod-Shift-Z ", Action: trayPick.With("pinned")}),
		{Title: "More", Keys: "mod-p", Items: []MenuItem{{Title: "A", Keys: "mod-s", Action: trayPick.With("a"), Role: MenuItemRoleSettings}}},
	}, "")
	if err != nil {
		t.Fatal(err)
	}
	want := []platform.MenuItem{
		{ID: "item0", Title: "Show", Key: kShow.String(), KeyLabel: app.KeystrokeLabel(kShow)},
		{ID: "item1", Separator: true},
		{ID: "off", Title: "Off", Key: kOff.String(), KeyLabel: app.KeystrokeLabel(kOff), Disabled: true},
		{ID: "pinned", Title: "Pinned", Key: kPinned.String(), KeyLabel: app.KeystrokeLabel(kPinned), Kind: platform.MenuItemCheckbox, Checked: true},
		{ID: "item4", Title: "More", Items: []platform.MenuItem{{ID: "item4/item0", Title: "A", Key: kSub.String(), KeyLabel: app.KeystrokeLabel(kSub)}}},
	}
	if len(menu) != len(want) {
		t.Fatalf("menu %+v", menu)
	}
	for i := range want {
		g, w := menu[i], want[i]
		if g.ID != w.ID || g.Title != w.Title || g.Key != w.Key || g.KeyLabel != w.KeyLabel || g.Kind != w.Kind || g.Separator != w.Separator || g.Disabled != w.Disabled ||
			g.Checked != w.Checked || g.Role != platform.MenuItemRoleNone || len(g.Items) != len(w.Items) ||
			len(w.Items) > 0 && (g.Items[0].ID != w.Items[0].ID || g.Items[0].Title != w.Items[0].Title ||
				g.Items[0].Key != w.Items[0].Key || g.Items[0].KeyLabel != w.Items[0].KeyLabel ||
				g.Items[0].Kind != w.Items[0].Kind || g.Items[0].Role != platform.MenuItemRoleNone) {
			t.Errorf("item %d: %+v, want %+v", i, g, w)
		}
	}
	if len(calls) != 3 || calls["item0"] != ActionCall(trayShow) || calls["pinned"] == nil || calls["item4/item0"] == nil {
		t.Fatalf("calls %v", calls)
	}
}

func TestTrayKeysDoNotRegisterBindings(t *testing.T) {
	h := headless(t, emptyView())
	shown, quitRequests := 0, 0
	var kShow, kQuit Keystroke
	h.Run(func(a *App) {
		var err error
		kShow, err = ParseKeystroke("mod-k")
		if err != nil {
			t.Fatal(err)
		}
		kQuit, err = ParseKeystroke("mod-q")
		if err != nil {
			t.Fatal(err)
		}
		a.On(trayShow.Handle(func(*Cx) error { shown++; return nil }))
		a.On(trayQuit.Handle(func(*Cx) error { a.RequestQuit(); return nil }))
		a.OnQuitRequest(func() bool { quitRequests++; return false })
		if _, err := a.NewTray(TrayOptions{
			Icon: trayIcon(),
			Menu: []MenuItem{
				{Title: "Show", Keys: "mod-k", Action: trayShow},
				{Title: "Quit", Keys: "mod-q", Action: trayQuit},
			},
		}); err != nil {
			t.Fatal(err)
		}
		if got := a.KeyBindings(); len(got) != 0 {
			t.Errorf("App.KeyBindings() = %+v, want empty", got)
		}
		for _, u := range a.KeyUses(kShow) {
			if u.Action != nil || u.Menu != "" {
				t.Errorf("KeyUses(mod-k) leaked tray binding: %+v", u)
			}
		}
		for _, u := range a.KeyUses(kQuit) {
			if u.Action != nil || u.Menu != "" {
				t.Errorf("KeyUses(mod-q) leaked tray binding: %+v", u)
			}
		}
		if slices.Contains(a.KeyConflicts(), kQuit) {
			t.Errorf("KeyConflicts() unexpectedly reported tray mod-q: %+v", a.KeyConflicts())
		}
	})
	if err := h.Press("mod-k"); err != nil {
		t.Fatal(err)
	}
	if err := h.Press("mod-q"); err != nil {
		t.Fatal(err)
	}
	if shown != 0 || quitRequests != 0 {
		t.Fatalf("window key presses triggered tray items: shown=%d quitRequests=%d", shown, quitRequests)
	}
}

// The close-to-tray workflow of a log viewer (Welog): closing hides the
// window while a tray host runs and asks to quit otherwise; the tray shows
// the window again and quits after confirmation.
func TestTrayCloseToTrayWorkflow(t *testing.T) {
	confirm := false
	var log []string
	var app *App
	h := NewHeadless(emptyView(), HeadlessOptions{OnCloseRequest: func(cx *Cx) bool {
		if app.TrayAvailable() && len(app.trays) > 0 {
			cx.Window().Hide()
			return false
		}
		app.RequestQuit()
		return false
	}})
	t.Cleanup(h.Close)
	h.Run(func(a *App) {
		app = a
		a.On(trayShow.Handle(func(*Cx) error { a.Windows()[0].Activate(); return nil }))
		a.On(trayQuit.Handle(func(*Cx) error { a.RequestQuit(); return nil }))
		a.OnQuitRequest(func() bool { log = append(log, "confirm?"); return confirm })
		a.OnQuit(func() { log = append(log, "quit") })
		a.NewTray(TrayOptions{Icon: trayIcon(), Tooltip: "Welog",
			Menu:       []MenuItem{{Title: "显示 Welog", Action: trayShow}, MenuSeparator, {Title: "退出 Welog", Keys: "mod-q", Action: trayQuit}},
			OnActivate: func() { a.Windows()[0].Activate() }})
	})
	if h.RequestClose() || h.Visible() {
		t.Fatal("close did not hide into the tray")
	}
	if err := h.ActivateTray(0); err != nil || !h.Visible() {
		t.Fatalf("tray click did not show the window: %v", err)
	}
	h.do(func() { h.Window().Hide() })
	if err := h.SelectTrayItem(0, "item0"); err != nil || !h.Visible() {
		t.Fatalf("tray menu did not show the window: %v", err)
	}
	h.SetTrayAvailable(false) // no tray host: closing asks to quit instead
	if h.RequestClose() || !h.Visible() {
		t.Fatal("closed or hid without a tray host")
	}
	h.SetTrayAvailable(true)
	h.do(func() { confirm = true })
	if err := h.SelectTrayItem(0, "item2"); err != nil {
		t.Fatal(err)
	}
	if want := []string{"confirm?", "confirm?", "quit"}; !slices.Equal(log, want) || h.Visible() {
		t.Fatalf("log %v, want %v (visible %v)", log, want, h.Visible())
	}
	if len(h.Trays()) != 0 {
		t.Fatal("tray left after quitting")
	}
}

// Agents reach tray actions through invoke, like menu bar items.
func TestTrayActionsForAgents(t *testing.T) {
	h := headless(t, emptyView())
	shown := 0
	h.Run(func(a *App) {
		a.On(trayShow.Handle(func(*Cx) error { shown++; return nil }))
		a.NewTray(TrayOptions{Icon: trayIcon(), Menu: []MenuItem{{Title: "Show", Action: trayShow}}})
	})
	c := h.Agent()
	if _, err := c.Hello(agent.HelloParams{Client: "test", Capabilities: []string{agent.CapInteract}}); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Invoke(agent.InvokeParams{Action: "traytest.show"}); err != nil || shown != 1 {
		t.Fatalf("invoke: %v, shown %d", err, shown)
	}
}

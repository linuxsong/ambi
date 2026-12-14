package ui

import (
	"context"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/text"
)

type clipboardMenuTestPlatform struct {
	menuTestPlatform
	clipboard string
}

func (p *clipboardMenuTestPlatform) NewWindow(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
	p.options, p.handler = opts, h
	return &fakeWindow{}, nil
}

func (p *clipboardMenuTestPlatform) ReadClipboard() (string, bool) {
	return p.clipboard, p.clipboard != ""
}
func (p *clipboardMenuTestPlatform) WriteClipboard(text string) { p.clipboard = text }

type macHostTestPlatform struct {
	menuTestPlatform
	procName string
}

func (p *macHostTestPlatform) HasApplicationMenu() bool { return true }
func (p *macHostTestPlatform) ProcessName() string      { return p.procName }

func TestMacMenuDiscreteModalBoundary(t *testing.T) {
	plat := &menuWebFocusPlatform{appMenu: true, nativeBar: true}
	fonts, err := text.NewFontSystem(text.Options{})
	must(t, err)
	app := newApp(plat, fonts)
	var reported []error
	app.OnError(func(err error) { reported = append(reported, err) })
	show := NewAction("test.mac.show", Interact)
	remove := NewAction("test.mac.remove", Mutate)
	accept := NewAction("test.mac.accept", Interact)
	open, removed := false, 0
	w := app.OpenWindow(WindowOptions{Width: 400, Height: 300}, newView(func(*Cx) Element {
		root := Div().ID("root").
			On(show.Handle(func(*Cx) error { open = true; return nil })).
			On(remove.Handle(func(*Cx) error { removed++; return nil })).
			On(accept.Handle(func(*Cx) error { open = false; return nil }))
		if open {
			root.Child(Dialog("dlg").ConfirmAction("Accept", accept))
		}
		return root
	})).rt
	must(t, app.SetMenus(Menu{Title: "File", Items: []MenuItem{
		{Title: "Show", Keys: "mod-o", Action: show},
		{Title: "Remove", Keys: "mod-d", Action: remove},
		{Title: "Accept", Keys: "mod-y", Action: accept},
	}}))
	w.produceFrame(true)
	// All four inputs arrive before the next display tick.
	sendDiscreteKey(w, "o", platform.Modifiers(modKey()), false)
	plat.onSelect("m0.1")
	if !open || w.presented.modal == nil || removed != 0 || len(reported) != 1 {
		t.Fatalf("key then menu: open=%v removed=%d errors=%v", open, removed, reported)
	}
	if _, ok := reported[0].(errModalBlocked); !ok {
		t.Fatalf("unexpected error: %v", reported[0])
	}
	plat.onSelect("m0.2")
	sendDiscreteKey(w, "d", platform.Modifiers(modKey()), false)
	if open || w.presented.modal != nil || removed != 1 || len(reported) != 1 {
		t.Fatalf("menu then key: open=%v removed=%d errors=%v", open, removed, reported)
	}
}

func TestMacMenuModel(t *testing.T) {
	t.Run("settings_title", func(t *testing.T) {
		p := &macHostTestPlatform{procName: "Notes"}
		app := newApp(p, nil)
		for _, tc := range []struct{ title, want string }{{"", "Settings…"}, {"设置…", "设置…"}} {
			must(t, app.SetMenus(Menu{Title: "Tools", Items: []MenuItem{
				{Role: MenuItemRoleSettings, Title: tc.title, Keys: "mod-,"},
			}}))
			if item := p.menus[0].Items[2]; item.Role != platform.MenuItemRoleSettings || item.Title != tc.want {
				t.Fatalf("relocated Settings = %+v, want title %q", item, tc.want)
			}
		}
	})

	t.Run("assembly_order_identity_and_strings", func(t *testing.T) {
		p := &macHostTestPlatform{procName: "ProcFallback"}
		app := newApp(p, nil)
		zh := Strings{
			Undo: "撤销", Redo: "重做", Cut: "剪切", Copy: "拷贝", Paste: "粘贴", SelectAll: "全选",
			MenuAbout:           func(n string) string { return "关于 " + n },
			MenuServices:        "服务",
			MenuHide:            func(n string) string { return "隐藏 " + n },
			MenuHideOthers:      "隐藏其他",
			MenuShowAll:         "全部显示",
			MenuQuit:            func(n string) string { return "退出 " + n },
			MenuEdit:            "编辑",
			MenuWindow:          "窗口",
			MenuMinimize:        "最小化",
			MenuZoom:            "缩放",
			MenuCloseWindow:     "关闭窗口",
			MenuBringAllToFront: "前置全部窗口",
			MenuEnterFullScreen: "进入全屏幕",
		}
		app.SetStrings(zh)

		act := NewAction("macmenu.cmd", Interact)
		file := Menu{Title: "文件", Items: []MenuItem{{Title: "新建", Keys: "mod-n", Action: act}}}
		help := Menu{Title: "帮助", Role: MenuRoleHelp}
		view := Menu{Title: "视图", Items: []MenuItem{{Title: "刷新", Action: act}}}
		must(t, app.SetMenus(file, help, view))

		var gotTitles []string
		var gotRoles []platform.MenuRole
		for _, m := range p.menus {
			gotTitles = append(gotTitles, m.Title)
			gotRoles = append(gotRoles, m.Role)
		}
		wantTitles := []string{"ProcFallback", "文件", "编辑", "窗口", "帮助", "视图"}
		wantRoles := []platform.MenuRole{
			platform.MenuRoleApplication, platform.MenuRoleNone, platform.MenuRoleEdit,
			platform.MenuRoleWindow, platform.MenuRoleHelp, platform.MenuRoleNone,
		}
		if !slices.Equal(gotTitles, wantTitles) || !slices.Equal(gotRoles, wantRoles) {
			t.Fatalf("menus = %v (%v), want %v (%v)", gotTitles, gotRoles, wantTitles, wantRoles)
		}
		appItems := p.menus[0].Items
		if appItems[0].Title != "关于 ProcFallback" || appItems[0].Role != platform.MenuItemRoleAbout || appItems[0].ID != "" {
			t.Fatalf("app About = %+v", appItems[0])
		}
		if appItems[2].Title != "服务" || appItems[2].Role != platform.MenuItemRoleServices {
			t.Fatalf("app Services = %+v", appItems[2])
		}
		if appItems[4].Title != "隐藏 ProcFallback" || appItems[4].Key != "mod-h" || appItems[4].Role != platform.MenuItemRoleHide {
			t.Fatalf("app Hide = %+v", appItems[4])
		}
		if appItems[8].Title != "退出 ProcFallback" || appItems[8].Key != "mod-q" || appItems[8].Role != platform.MenuItemRoleQuit {
			t.Fatalf("app Quit = %+v", appItems[8])
		}

		// AppIdentity.Name takes precedence over platform.ProcessName.
		app.identity.Name = "我的笔记"
		must(t, app.SetMenus())
		if len(p.menus) != 3 || p.menus[0].Title != "我的笔记" ||
			p.menus[0].Items[0].Title != "关于 我的笔记" ||
			p.menus[0].Items[8].Title != "退出 我的笔记" ||
			p.menus[1].Title != "编辑" || p.menus[2].Title != "窗口" {
			t.Fatalf("empty SetMenus with identity = %+v", p.menus)
		}

		// SetStrings updates default macOS menus even when user menus are empty.
		zh2 := zh
		zh2.MenuWindow = "视窗"
		zh2.MenuEdit = "修改"
		app.SetStrings(zh2)
		if p.menus[1].Title != "修改" || p.menus[2].Title != "视窗" {
			t.Fatalf("SetStrings did not update default macOS menu titles: %+v", p.menus)
		}
	})

	t.Run("relocation_empty_drop_and_empty_standard_titles", func(t *testing.T) {
		p := &macHostTestPlatform{procName: "Notes"}
		app := newApp(p, nil)
		app.SetStrings(Strings{
			Copy:                "拷贝",
			MenuAbout:           func(n string) string { return "关于 " + n },
			MenuQuit:            func(n string) string { return "退出 " + n },
			MenuEnterFullScreen: "全屏",
		})
		customQuit := NewAction("macmenu.quit", Interact)
		tools := Menu{Title: "Tools", Items: []MenuItem{
			MenuSeparator,
			{Role: MenuItemRoleAbout}, // empty title filled from Strings
			{Title: "Settings…", Role: MenuItemRoleSettings, Keys: "mod-,"},
		}}
		// Plain English "Window" and "Edit" without MenuRole must not suppress defaults.
		fakeWin := Menu{Title: "Window", Items: []MenuItem{
			{Role: MenuItemRoleCopy, Keys: "mod-c"},
			{Role: MenuItemRoleQuit, Title: "自定义退出", Keys: "mod-q", Action: customQuit},
		}}
		// MenuRoleWindow whose items all relocate becomes empty and falls back to default Window.
		relocatedWin := Menu{Title: "WillVanish", Role: MenuRoleWindow, Items: []MenuItem{
			MenuSeparator,
			{Title: "Hide App", Role: MenuItemRoleHide},
		}}
		must(t, app.SetMenus(tools, fakeWin, relocatedWin))

		var titles []string
		for _, m := range p.menus {
			titles = append(titles, m.Title)
		}
		// Tools vanished after relocating About+Settings; Edit is inserted after fakeWin (index 1 in visible).
		want := []string{"Notes", "Window", "Edit", "Window"}
		if !slices.Equal(titles, want) {
			t.Fatalf("assembled titles = %v, want %v", titles, want)
		}
		if p.menus[1].Items[0].Title != "拷贝" || p.menus[1].Items[0].ID != "" {
			t.Fatalf("empty standard item title or ID unexpected: %+v", p.menus[1].Items[0])
		}
		if len(p.menus[1].Items) != 1 {
			t.Fatalf("relocated Quit still left in user menu: %+v", p.menus[1].Items)
		}

		// App menu has user's About, Settings, Services, user's Hide, HideOthers, ShowAll, and custom Quit.
		appItems := p.menus[0].Items
		about := appItems[0]
		settings := appItems[2]
		hide := appItems[6]
		quit := appItems[len(appItems)-1]
		if about.Title != "关于 Notes" || about.ID != "" {
			t.Fatalf("relocated About = %+v", about)
		}
		if settings.Title != "Settings…" || settings.Role != platform.MenuItemRoleSettings {
			t.Fatalf("relocated Settings = %+v", settings)
		}
		if hide.Title != "Hide App" || hide.Role != platform.MenuItemRoleHide || hide.Key != "" {
			t.Fatalf("relocated Hide = %+v", hide)
		}
		if quit.Title != "自定义退出" || quit.Role != platform.MenuItemRoleQuit || quit.ID == "" {
			t.Fatalf("relocated custom Quit = %+v", quit)
		}
		// Ensure custom Quit replaced default Quit rather than keeping two Quit items.
		quitCount := 0
		for _, it := range appItems {
			if it.Role == platform.MenuItemRoleQuit {
				quitCount++
			}
		}
		if quitCount != 1 {
			t.Fatalf("Quit count = %d, want 1", quitCount)
		}

		// Providing explicit MenuRoleEdit and MenuRoleWindow with surviving items suppresses defaults.
		must(t, app.SetMenus(
			Menu{Title: "文件", Items: []MenuItem{{Title: "打开"}}},
			Menu{Title: "我的编辑", Role: MenuRoleEdit, Items: []MenuItem{{Title: "撤回", Role: MenuItemRoleUndo}}},
			Menu{Title: "我的窗口", Role: MenuRoleWindow, Items: []MenuItem{{Role: MenuItemRoleFullScreen, Keys: "ctrl-cmd-f"}}},
			Menu{Title: "我的帮助", Role: MenuRoleHelp},
		))
		titles = titles[:0]
		for _, m := range p.menus {
			titles = append(titles, m.Title)
		}
		wantCustom := []string{"Notes", "文件", "我的编辑", "我的窗口", "我的帮助"}
		if !slices.Equal(titles, wantCustom) {
			t.Fatalf("explicit roles titles = %v, want %v", titles, wantCustom)
		}
		if p.menus[3].Items[0].Title != "全屏" || p.menus[3].Role != platform.MenuRoleWindow || p.menus[4].Role != platform.MenuRoleHelp {
			t.Fatalf("localized Window/Help = %+v", p.menus[3:])
		}
	})

	t.Run("validation_errors", func(t *testing.T) {
		p := &macHostTestPlatform{procName: "App"}
		app := newApp(p, nil)
		var reported []error
		app.OnError(func(err error) { reported = append(reported, err) })

		err := app.SetMenus(
			Menu{Title: "Edit1", Role: MenuRoleEdit, Items: []MenuItem{
				{Title: "Copy1", Role: MenuItemRoleCopy},
				{Title: "Sub", Items: []MenuItem{{Title: "Bad", Role: MenuItemRolePaste}}},
			}},
			Menu{Title: "Edit2", Role: MenuRoleEdit, Items: []MenuItem{
				{Title: "Copy2", Role: MenuItemRoleCopy},
				MenuCheckboxItem(true, MenuItem{Title: "Check", Role: MenuItemRoleAbout}),
				{Title: "UnknownItem", Role: MenuItemRole(250)},
			}},
			Menu{Title: "BadTop", Role: MenuRole(250), Items: []MenuItem{{Title: "X"}}},
		)
		if err == nil {
			t.Fatal("expected validation errors, got nil")
		}
		for _, wantSub := range []string{
			"unknown menu role",
			"duplicate menu role edit",
			"duplicate menu role copy",
			"direct ordinary leaf",
			"MenuCheckboxItem cannot have a MenuItemRole",
			"unknown menu role 250",
		} {
			if !strings.Contains(err.Error(), wantSub) {
				t.Errorf("error %v missing substring %q", err, wantSub)
			}
		}
		if len(reported) < 5 {
			t.Fatalf("reported errors = %v", reported)
		}
	})

	t.Run("key_plan_replacements", func(t *testing.T) {
		app := newApp(&macHostTestPlatform{procName: "App"}, nil)
		act := NewAction("macmenu.keytest", Interact)
		must(t, app.SetMenus(
			Menu{Title: "File", Items: []MenuItem{
				{Title: "Exit", Role: MenuItemRoleQuit, Keys: "mod-q", Action: act},
			}},
			Menu{Title: "Win", Role: MenuRoleWindow, Items: []MenuItem{
				{Title: "Min", Role: MenuItemRoleMinimize, Keys: "mod-m", Action: act},
			}},
		))
		plan := buildMacMenuPlan(app.menus, nil, app.resolvedStrings(), app.macAppName())
		for _, u := range plan.builtinAppUses {
			if u.Builtin == "macOS menu: Quit" {
				t.Fatalf("builtinAppUses kept Quit after MenuItemRoleQuit replacement: %+v", plan.builtinAppUses)
			}
		}
		if len(plan.builtinWinUses) != 0 {
			t.Fatalf("builtinWinUses = %+v, want empty when user MenuRoleWindow exists", plan.builtinWinUses)
		}
		if runtime.GOOS == "darwin" {
			if slices.Contains(app.KeyConflicts(), Keystroke{Mods: ModCmd, Key: "q"}) {
				t.Fatalf("custom Quit with mod-q conflicted with itself: %v", app.KeyConflicts())
			}
			if slices.Contains(app.KeyConflicts(), Keystroke{Mods: ModCmd, Key: "m"}) {
				t.Fatalf("custom Window with mod-m conflicted with default Window: %v", app.KeyConflicts())
			}
		}
	})
}

func TestEditMenuEditorCompletion(t *testing.T) {
	for _, tc := range []struct {
		role      MenuItemRole
		key, want string
		anchor    int
	}{
		{MenuItemRoleUndo, "mod-z", "a", 1},
		{MenuItemRolePaste, "mod-v", "abc", 3},
		{MenuItemRoleSelectAll, "mod-a", "ab", 0},
	} {
		for _, route := range []string{"menu", "keyboard"} {
			t.Run(tc.key+"/"+route, func(t *testing.T) {
				value := "a"
				h := headless(t, newView(func(*Cx) Element {
					return Editor("q", value).OnChange(func(_ *Cx, s string) { value = s }).
						Complete(func(_ *Cx, r *CompletionRequest) {
							if r.Trigger == TriggerTyping {
								r.Show([]Completion{{Label: "abc", To: r.Caret}})
								r.Go(func(ctx context.Context) []Completion {
									<-ctx.Done()
									return nil
								})
							}
						})
				}))
				must(t, h.SetClipboardData(DataPackage{Text: "c"}))
				h.Focus("q")
				h.Type("b")
				var before, after completionState
				h.do(func() { before = h.w.states["q"].edit.cmp })
				if !before.open || !before.pending {
					t.Fatalf("expected a list and a pending request: %+v", before)
				}
				if route == "menu" {
					h.do(func() { h.w.runEditMenuRole(tc.role) })
				} else {
					must(t, h.Press(tc.key))
				}
				h.do(func() { after = h.w.states["q"].edit.cmp })
				if after.open || after.pending || after.seq != before.seq+1 {
					t.Fatalf("completion after command = %+v, previous sequence %d", after, before.seq)
				}
				if s, caret, anchor := h.FieldText("q"); s != tc.want || value != tc.want || caret != len(tc.want) || anchor != tc.anchor {
					t.Fatalf("text %q, value %q, caret %d, anchor %d", s, value, caret, anchor)
				}
				h.Settle()
				noErrors(t, h)
			})
		}
	}
}

func TestEditRoleMenuKeys(t *testing.T) {
	const shortcut = "ctrl-shift-k"
	k, err := ParseKeystroke(shortcut)
	must(t, err)
	var calls int
	h := headless(t, newView(func(*Cx) Element {
		return Div().Column().On(testKeyA.Handle(func(*Cx) error { calls++; return nil })).
			Child(TextField("field", "abc").OnChange(func(*Cx, string) {}), Button("other", "Other"))
	}))
	item := MenuItem{Title: "Everything", Role: MenuItemRoleSelectAll, Keys: shortcut}
	setMenuBarTestMenus(t, h, Menu{Title: "Edit", Items: []MenuItem{item}})
	want := []KeyUse{{Keys: k, Menu: "Edit > Everything"}}
	if got := h.App().KeyBindings(); !slices.Equal(got, want) {
		t.Fatalf("KeyBindings = %+v, want %+v", got, want)
	}
	if got := h.App().KeyUses(k); !slices.Equal(got, want) {
		t.Fatalf("KeyUses = %+v, want %+v", got, want)
	}
	h.Focus("field")
	must(t, h.Press(shortcut))
	if _, caret, anchor := h.FieldText("field"); caret != 3 || anchor != 0 {
		t.Fatalf("Select All: caret %d anchor %d", caret, anchor)
	}
	must(t, h.Press("left"))
	checkUnselected := func() {
		t.Helper()
		if text, caret, anchor := h.FieldText("field"); text != "abc" || caret != anchor {
			t.Fatalf("unexpected edit: %q caret %d anchor %d", text, caret, anchor)
		}
	}
	h.Focus("other")
	var consumed bool
	h.do(func() {
		consumed = h.w.key(platform.KeyEvent{Down: true, Key: "k", Mods: platform.ModCtrl | platform.ModShift})
	})
	if consumed || h.Focused() != "other" {
		t.Fatal("unavailable edit role consumed the shortcut or moved focus")
	}
	checkUnselected()
	h.Focus("field")
	h.Run(func(a *App) { err = a.BindKeys(k.Bind(testKeyA)) })
	must(t, err)
	must(t, h.Press(shortcut))
	checkUnselected()
	if calls != 1 {
		t.Fatalf("BindKeys handler called %d times", calls)
	}
	h.Run(func(a *App) { err = a.SetKeyBindings() })
	must(t, err)
	item.Disabled = true
	// Use a non-native key so macOS does not list an unavailable key equivalent.
	item.Keys = "f8"
	setMenuBarTestMenus(t, h, Menu{Title: "Edit", Items: []MenuItem{item}})
	must(t, h.Press(item.Keys))
	checkUnselected()
	if len(h.App().KeyBindings()) != 0 || len(h.App().KeyUses(Keystroke{Key: KeyF8})) != 0 {
		t.Fatal("disabled edit shortcut listed as executable")
	}
	noErrors(t, h)

	// SetMenus also rejects roles below a submenu, even when the parent is disabled.
	item.Disabled = false
	h.Run(func(a *App) {
		err = a.SetMenus(Menu{Title: "Edit", Items: []MenuItem{{Title: "More", Disabled: true, Items: []MenuItem{item}}}})
	})
	if err == nil || !strings.Contains(err.Error(), "direct ordinary leaf") || len(h.App().KeyBindings()) != 0 {
		t.Fatalf("disabled submenu role: err %v bindings %+v", err, h.App().KeyBindings())
	}
	must(t, h.Press(item.Keys))
	checkUnselected()
}

func TestEditMenuRolesExecution(t *testing.T) {
	t.Run("menubar_textfield_and_selectable_text", func(t *testing.T) {
		val := "hello"
		customCalled := 0
		customAct := NewAction("editrole.custom", Interact)
		v := newView(func(cx *Cx) Element {
			return Div().ID("root").Column().SizeFull().On(customAct.Handle(func(*Cx) error {
				customCalled++
				return nil
			})).Child(
				MenuBar(),
				TextField("tf", val).Width(200).OnChange(func(_ *Cx, s string) { val = s }),
				Text("Copyable text").ID("sel").Selectable(),
				Button("btn", "Other"),
			)
		})
		h := NewHeadless(v, HeadlessOptions{Width: 500, Height: 300, verifyIncremental: true})
		defer h.Close()

		h.Run(func(a *App) {
			must(t, a.SetMenus(Menu{
				Title: "", Role: MenuRoleEdit,
				Items: []MenuItem{
					{ID: "undo", Role: MenuItemRoleUndo},
					{ID: "redo", Role: MenuItemRoleRedo},
					{ID: "cut", Role: MenuItemRoleCut},
					{ID: "copy", Role: MenuItemRoleCopy},
					{ID: "paste", Role: MenuItemRolePaste},
					{ID: "all", Role: MenuItemRoleSelectAll},
					{ID: "custom", Title: "Custom Copy", Role: MenuItemRoleNone, Action: customAct},
				},
			}))
		})

		// Standard empty-title menu and items read App.Strings.
		if barTitle := h.Find(menuBarID + "/menu0"); barTitle == nil || barTitle.Label != "Edit" {
			t.Fatalf("MenuBar title = %+v, want Edit", barTitle)
		}
		h.Run(func(a *App) {
			a.SetStrings(Strings{
				MenuEdit: "编辑", Undo: "撤销", Redo: "重做", Cut: "剪切", Copy: "拷贝", Paste: "粘贴", SelectAll: "全选",
			})
		})
		if barTitle := h.Find(menuBarID + "/menu0"); barTitle == nil || barTitle.Label != "编辑" {
			t.Fatalf("MenuBar title after SetStrings = %+v, want 编辑", barTitle)
		}

		chooseEdit := func(id string) {
			t.Helper()
			must(t, h.Click(menuBarID+"/menu0"))
			item := h.Find(menuBarID + "/menu0/menu/" + id)
			if item == nil {
				t.Fatalf("menu item %q not found", id)
			}
			must(t, h.Click(item.ID))
		}

		// Focused TextField: Type, SelectAll, Copy, Cut, Paste, Undo, Redo.
		h.Focus("root/tf")
		h.Type(" world")
		if got, _, _ := h.FieldText("root/tf"); got != "hello world" {
			t.Fatalf("typed text = %q", got)
		}
		must(t, h.Click(menuBarID+"/menu0"))
		if cp := h.Find(menuBarID + "/menu0/menu/copy"); cp == nil || cp.Label != "拷贝" {
			t.Fatalf("menu item copy = %+v, want Label 拷贝", cp)
		}
		must(t, h.Click(menuBarID+"/menu0/menu/all"))
		chooseEdit("copy")
		if h.Clipboard() != "hello world" {
			t.Fatalf("clipboard after MenuBar Copy = %q, want hello world", h.Clipboard())
		}
		chooseEdit("cut")
		if got, _, _ := h.FieldText("root/tf"); got != "" || h.Clipboard() != "hello world" {
			t.Fatalf("after Cut: text=%q clip=%q", got, h.Clipboard())
		}
		chooseEdit("undo")
		if got, _, _ := h.FieldText("root/tf"); got != "hello world" {
			t.Fatalf("after Undo: text=%q, want hello world", got)
		}
		chooseEdit("redo")
		if got, _, _ := h.FieldText("root/tf"); got != "" {
			t.Fatalf("after Redo: text=%q, want empty", got)
		}
		chooseEdit("paste")
		if got, _, _ := h.FieldText("root/tf"); got != "hello world" {
			t.Fatalf("after Paste: text=%q, want hello world", got)
		}
		chooseEdit("custom")
		if customCalled != 1 {
			t.Fatalf("custom action calls = %d, want 1", customCalled)
		}

		// Focused selectable Text: SelectAll + Copy work; Cut/Paste/Undo are safe no-ops.
		h.Focus("root/sel")
		h.App().writeClipboardText("stale")
		chooseEdit("all")
		chooseEdit("copy")
		if h.Clipboard() != "Copyable text" {
			t.Fatalf("selectable Copy clipboard = %q, want Copyable text", h.Clipboard())
		}
		chooseEdit("cut")
		chooseEdit("undo")

		// Focused Button: edit roles are safe no-ops.
		h.Focus("root/btn")
		chooseEdit("paste")
		chooseEdit("copy")
		noErrors(t, h)
	})

	t.Run("native_menu_non_mac_edit_roles", func(t *testing.T) {
		p := &clipboardMenuTestPlatform{}
		fonts, err := text.NewFontSystem(text.Options{})
		must(t, err)
		app := newApp(p, fonts)
		val := "abc"
		win := app.OpenWindow(WindowOptions{}, newView(func(*Cx) Element {
			return Div().ID("root").Child(TextField("tf", val).Width(200).OnChange(func(_ *Cx, s string) { val = s }))
		}))
		p.handler.Frame(platform.FrameInfo{})
		p.handler.FocusChanged(true)

		must(t, app.SetMenus(Menu{
			Title: "Edit",
			Role:  MenuRoleEdit,
			Items: []MenuItem{
				{Role: MenuItemRoleSelectAll, Keys: "mod-a"},
				{Role: MenuItemRoleCopy, Keys: "mod-c"},
				{Role: MenuItemRoleCut, Keys: "mod-x"},
				{Role: MenuItemRoleUndo, Keys: "mod-z"},
				{Role: MenuItemRoleRedo, Keys: "mod-shift-z"},
				{Role: MenuItemRolePaste, Keys: "mod-v"},
			},
		}))
		// Non-macOS MenuRoleEdit gets no special macOS relocation and assigns IDs for Edit roles.
		items := p.menus[0].Items
		if len(items) != 6 || items[0].ID == "" || items[0].Title != "Select All" {
			t.Fatalf("native non-mac items = %+v", items)
		}

		win.rt.setFocus("root/tf", false)
		win.rt.textInput("!")
		p.handler.Frame(platform.FrameInfo{})

		p.selectItem(items[0].ID) // Select All
		p.selectItem(items[1].ID) // Copy
		if got, _ := p.ReadClipboard(); got != "abc!" {
			t.Fatalf("native Copy clipboard = %q, want abc!", got)
		}
		p.selectItem(items[2].ID) // Cut
		if val != "" {
			t.Fatalf("native Cut val = %q, want empty", val)
		}
		p.selectItem(items[3].ID) // Undo
		if val != "abc!" {
			t.Fatalf("native Undo val = %q, want abc!", val)
		}
		p.selectItem(items[4].ID) // Redo
		if val != "" {
			t.Fatalf("native Redo val = %q, want empty", val)
		}
		p.selectItem(items[5].ID) // Paste
		if val != "abc!" {
			t.Fatalf("native Paste val = %q, want abc!", val)
		}
	})
}

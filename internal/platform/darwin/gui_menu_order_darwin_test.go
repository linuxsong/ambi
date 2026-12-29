//go:build darwin && !ios && arm64

package darwin

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ebitengine/purego/objc"

	"github.com/linuxsong/ambi/internal/platform"
)

func TestGUIMenuBarOrder(t *testing.T) {
	requireGUI(t)
	defer onMain(t, func() { gui.SetMenus(nil, nil) })
	for _, tt := range []struct {
		name     string
		menus    []platform.Menu
		wantHelp int // index in menus, -1 if none
		wantWin  int // index in menus, -1 if none
	}{
		{
			name: "localized roles keep order and register AppKit menus",
			menus: []platform.Menu{
				{Title: "应用", Role: platform.MenuRoleApplication, Items: []platform.MenuItem{{Title: "关于", Role: platform.MenuItemRoleAbout}}},
				{Title: "文件", Items: []platform.MenuItem{{Title: "打开", ID: "open"}}},
				{Title: "编辑", Role: platform.MenuRoleEdit, Items: []platform.MenuItem{{Title: "撤销", Key: "mod-z", Role: platform.MenuItemRoleUndo}}},
				{Title: "窗口", Role: platform.MenuRoleWindow, Items: []platform.MenuItem{{Title: "最小化", Key: "mod-m", Role: platform.MenuItemRoleMinimize}}},
				{Title: "帮助", Role: platform.MenuRoleHelp},
			},
			wantWin:  3,
			wantHelp: 4,
		},
		{
			name: "English titles without MenuRole do not register Help or Window",
			menus: []platform.Menu{
				{Title: "App", Role: platform.MenuRoleApplication, Items: []platform.MenuItem{{Title: "About", Role: platform.MenuItemRoleAbout}}},
				{Title: "Window", Items: []platform.MenuItem{{Title: "Command", ID: "cmd"}}},
				{Title: "Help", Items: []platform.MenuItem{{Title: "Topic", ID: "topic"}}},
			},
			wantWin:  -1,
			wantHelp: -1,
		},
		{
			name:     "empty menus clear AppKit registrations",
			menus:    nil,
			wantWin:  -1,
			wantHelp: -1,
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			onMain(t, func() {
				gui.SetMenus(tt.menus, nil)
				main := send(gui.nsApp, "mainMenu")
				var got []string
				var helpSub, winSub objc.ID
				n := int(send(main, "numberOfItems"))
				if n != len(tt.menus) {
					mainFatalf("main menu item count = %d, want %d", n, len(tt.menus))
				}
				var subs []objc.ID
				for i := range n {
					item := send(main, "itemAtIndex:", int64(i))
					got = append(got, goString(send(item, "title")))
					sub := send(item, "submenu")
					subs = append(subs, sub)
					if i == tt.wantHelp {
						helpSub = sub
					}
					if i == tt.wantWin {
						winSub = sub
					}
				}
				var wantTitles []string
				for _, m := range tt.menus {
					wantTitles = append(wantTitles, m.Title)
				}
				if !slices.Equal(got, wantTitles) {
					t.Errorf("menu titles = %v, want %v", got, wantTitles)
				}
				if send(gui.nsApp, "helpMenu") != helpSub {
					t.Errorf("helpMenu = %#x, want %#x", send(gui.nsApp, "helpMenu"), helpSub)
				}
				gotWin := send(gui.nsApp, "windowsMenu")
				if tt.wantWin >= 0 {
					if gotWin != winSub {
						t.Errorf("windowsMenu = %#x, want %#x", gotWin, winSub)
					}
				} else if slices.Contains(subs, gotWin) {
					t.Errorf("menu without MenuRoleWindow was registered as windowsMenu = %#x", gotWin)
				}
			})
		})
	}
}

func TestGUIMenuKeyEquivalentOrder(t *testing.T) {
	requireVisibleGUI(t)
	w := openWindow(t, platform.WindowOptions{Title: "Menu shortcut order", Width: 240, Height: 120}, &recorder{})
	defer onMain(t, func() { gui.SetMenus(nil, nil) })
	defer onMain(t, w.Activate)
	onMain(t, w.Activate)
	waitFor(t, "key window", 3*time.Second, func() bool {
		var focused bool
		onMain(t, func() { focused = send(gui.nsApp, "keyWindow") == w.nsWindow })
		return focused
	})

	var selected string
	onMain(t, func() {
		gui.SetMenus([]platform.Menu{
			{Title: "应用", Role: platform.MenuRoleApplication, Items: []platform.MenuItem{
				{Title: "退出", Key: "mod-q", Role: platform.MenuItemRoleQuit},
			}},
			{Title: "窗口", Role: platform.MenuRoleWindow, Items: []platform.MenuItem{
				{Title: "最小化", Key: "mod-m", Role: platform.MenuItemRoleMinimize},
			}},
			{Title: "帮助", Role: platform.MenuRoleHelp, Items: []platform.MenuItem{
				{ID: "help.command", Title: "帮助命令", Key: "mod-m"},
			}},
		}, func(id string) { selected = id })
	})
	var handled bool
	onMain(t, func() {
		main := send(gui.nsApp, "mainMenu")
		ev := keyEvent(t, w, evKeyDown, 46, "m", flagCommand, false)
		handled = sendBool(main, "performKeyEquivalent:", ev)
	})
	if !handled || selected != "" {
		t.Fatalf("Command+M handled=%t, selected=%q, want Minimize", handled, selected)
	}
	waitState(t, w, "minimized by Window shortcut", 3*time.Second, func(s windowState) bool { return s.miniaturized })
	onMain(t, w.Activate)
	waitState(t, w, "restored", 3*time.Second, func(s windowState) bool { return !s.miniaturized && s.visible })
}

// TestGUILocalizedMacMenusAppKitBehavior verifies that localized Chinese menus
// with typed MenuRole and MenuItemRole register Help search / Windows / Services
// properly and observes whether AppKit auto-injects Dictation/Emoji into a
// non-English Edit menu or rewrites Enter Full Screen.
func TestGUILocalizedMacMenusAppKitBehavior(t *testing.T) {
	requireGUI(t)
	_ = openWindow(t, platform.WindowOptions{Title: "Localized menu behavior", Hidden: true}, &recorder{})
	defer onMain(t, func() { gui.SetMenus(nil, nil) })

	var editItems, winActions, appActions []string
	var fullScreenTitle, fullScreenKey string
	var hasHelp, hasWin, hasServices bool
	onMain(t, func() {
		gui.SetMenus([]platform.Menu{
			{Title: "我的应用", Role: platform.MenuRoleApplication, Items: []platform.MenuItem{
				{Title: "关于 我的应用", Role: platform.MenuItemRoleAbout},
				{Separator: true},
				{Title: "服务", Role: platform.MenuItemRoleServices},
				{Separator: true},
				{Title: "隐藏 我的应用", Key: "mod-h", Role: platform.MenuItemRoleHide},
				{Title: "隐藏其他", Key: "mod-alt-h", Role: platform.MenuItemRoleHideOthers},
				{Title: "全部显示", Role: platform.MenuItemRoleShowAll},
				{Separator: true},
				{Title: "退出 我的应用", Key: "mod-q", Role: platform.MenuItemRoleQuit},
			}},
			{Title: "编辑", Role: platform.MenuRoleEdit, Items: []platform.MenuItem{
				{Title: "撤销", Key: "mod-z", Role: platform.MenuItemRoleUndo},
				{Title: "重做", Key: "mod-shift-z", Role: platform.MenuItemRoleRedo},
				{Separator: true},
				{Title: "剪切", Key: "mod-x", Role: platform.MenuItemRoleCut},
				{Title: "拷贝", Key: "mod-c", Role: platform.MenuItemRoleCopy},
				{Title: "粘贴", Key: "mod-v", Role: platform.MenuItemRolePaste},
				{Title: "全选", Key: "mod-a", Role: platform.MenuItemRoleSelectAll},
			}},
			{Title: "窗口", Role: platform.MenuRoleWindow, Items: []platform.MenuItem{
				{Title: "最小化", Key: "mod-m", Role: platform.MenuItemRoleMinimize},
				{Title: "缩放", Role: platform.MenuItemRoleZoom},
				{Separator: true},
				{Title: "关闭窗口", Key: "mod-w", Role: platform.MenuItemRoleCloseWindow},
				{Separator: true},
				{Title: "前置全部窗口", Role: platform.MenuItemRoleBringAllToFront},
				{Title: "进入全屏幕", Key: "ctrl-cmd-f", Role: platform.MenuItemRoleFullScreen},
			}},
			{Title: "帮助", Role: platform.MenuRoleHelp},
		}, nil)

		main := send(gui.nsApp, "mainMenu")
		appSub := send(send(main, "itemAtIndex:", int64(0)), "submenu")
		editSub := send(send(main, "itemAtIndex:", int64(1)), "submenu")
		winSub := send(send(main, "itemAtIndex:", int64(2)), "submenu")
		helpSub := send(send(main, "itemAtIndex:", int64(3)), "submenu")

		for i := int64(0); i < int64(send(appSub, "numberOfItems")); i++ {
			it := send(appSub, "itemAtIndex:", i)
			if sendBool(it, "isSeparatorItem") || send(it, "submenu") != 0 {
				continue
			}
			appActions = append(appActions, selName(objc.SEL(send(it, "action"))))
		}

		send(editSub, "update")
		for i := int64(0); i < int64(send(editSub, "numberOfItems")); i++ {
			it := send(editSub, "itemAtIndex:", i)
			if sendBool(it, "isSeparatorItem") {
				editItems = append(editItems, "-")
				continue
			}
			act := objc.SEL(send(it, "action"))
			editItems = append(editItems, goString(send(it, "title"))+":"+selName(act))
		}

		send(winSub, "update")
		for i := int64(0); i < int64(send(winSub, "numberOfItems")); i++ {
			it := send(winSub, "itemAtIndex:", i)
			if sendBool(it, "isSeparatorItem") {
				continue
			}
			act := objc.SEL(send(it, "action"))
			winActions = append(winActions, selName(act))
			if act == sel("toggleFullScreen:") {
				fullScreenTitle = goString(send(it, "title"))
				fullScreenKey = goString(send(it, "keyEquivalent"))
			}
		}

		hasHelp = send(gui.nsApp, "helpMenu") == helpSub && helpSub != 0
		hasWin = send(gui.nsApp, "windowsMenu") == winSub && winSub != 0
		hasServices = send(gui.nsApp, "servicesMenu") != 0
	})

	if !hasHelp || !hasWin || !hasServices {
		t.Fatalf("AppKit menu registration failed: help=%v win=%v services=%v", hasHelp, hasWin, hasServices)
	}
	wantApp := []string{"orderFrontStandardAboutPanel:", "hide:", "hideOtherApplications:", "unhideAllApplications:", "terminate:"}
	if !slices.Equal(appActions, wantApp) {
		t.Fatalf("localized App actions = %v, want %v", appActions, wantApp)
	}
	for _, want := range []string{"撤销:undo:", "重做:redo:", "剪切:cut:", "拷贝:copy:", "粘贴:paste:", "全选:selectAll:"} {
		if !slices.Contains(editItems, want) {
			t.Fatalf("localized Edit items %v missing %q", editItems, want)
		}
	}
	for _, want := range []string{"performMiniaturize:", "performZoom:", "performClose:", "arrangeInFront:", "toggleFullScreen:"} {
		if !slices.Contains(winActions, want) {
			t.Fatalf("localized Window actions %v missing %q", winActions, want)
		}
	}
	if fullScreenTitle == "" {
		t.Fatal("toggleFullScreen: item missing from localized Window menu")
	}
	if !isExpectedLocalizedFullScreenTitle(fullScreenTitle) {
		t.Fatalf("unexpected localized toggleFullScreen: title = %q", fullScreenTitle)
	}
	if !strings.EqualFold(fullScreenKey, "f") {
		t.Fatalf("toggleFullScreen: keyEquivalent = %q, want %q", fullScreenKey, "f")
	}
	t.Logf("localized Edit menu items: %s", strings.Join(editItems, " | "))
	t.Logf("localized toggleFullScreen: title = %q", fullScreenTitle)
}

func isExpectedLocalizedFullScreenTitle(title string) bool {
	return strings.Contains(title, "全屏") ||
		strings.Contains(title, "全螢幕") ||
		strings.Contains(strings.ToLower(title), "full screen")
}

func selName(s objc.SEL) string {
	if s == 0 {
		return ""
	}
	return selGetName(s)
}

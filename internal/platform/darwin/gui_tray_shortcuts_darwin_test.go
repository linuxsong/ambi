//go:build darwin && !ios && arm64

package darwin

import (
	"bufio"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"

	"github.com/linuxsong/ambi/internal/platform"
)

// shortcutAppHandler records QuitRequested on the UI thread without quitting,
// modeling an OnQuitRequest handler that cancels exit after asking once.
type shortcutAppHandler struct {
	mu    sync.Mutex
	quits int
	file  string
}

func (h *shortcutAppHandler) QuitRequested() {
	h.mu.Lock()
	h.quits++
	n := h.quits
	file := h.file
	h.mu.Unlock()
	if file != "" {
		_ = os.WriteFile(file, []byte(fmt.Sprintf("%d\n", n)), 0o600)
	}
}

func (h *shortcutAppHandler) Terminate()                {}
func (h *shortcutAppHandler) Reopen(bool) bool          { return false }
func (h *shortcutAppHandler) TrayAvailableChanged(bool) {}
func (h *shortcutAppHandler) count() int                { h.mu.Lock(); defer h.mu.Unlock(); return h.quits }
func (h *shortcutAppHandler) reset()                    { h.mu.Lock(); h.quits = 0; h.mu.Unlock() }

func syntheticKeyEvent(winNum int64, typ uint64, code uint16, chars string, flags uint64) objc.ID {
	ns := nsString(chars)
	ev := msgKeyEvent(class("NSEvent"),
		sel("keyEventWithType:location:modifierFlags:timestamp:windowNumber:context:characters:charactersIgnoringModifiers:isARepeat:keyCode:"),
		typ, nsPoint{}, flags, 0, winNum, 0, ns, ns, false, code)
	if ev == 0 {
		panic("syntheticKeyEvent failed")
	}
	return ev
}

func frontmostPID() int {
	ws := send(class("NSWorkspace"), "sharedWorkspace")
	app := send(ws, "frontmostApplication")
	if app == 0 {
		return 0
	}
	return int(int32(send(app, "processIdentifier")))
}

// TestGUITrayShortcutsPeer acts as an independent foreground application when
// validating that Cmd+Q inside an open tray menu targets only the tray item.
func TestGUITrayShortcutsPeer(t *testing.T) {
	if os.Getenv("AMBI_TRAY_SHORTCUT_PEER") != "1" {
		t.Skip("helper subprocess for TestGUITrayShortcuts")
	}
	requireVisibleGUI(t)
	countFile := os.Getenv("AMBI_TRAY_SHORTCUT_PEER_FILE")
	h := &shortcutAppHandler{file: countFile}
	onMain(t, func() { gui.SetAppHandler(h) })
	t.Cleanup(func() { onMain(t, func() { gui.SetAppHandler(nil) }) })

	w := openWindow(t, platform.WindowOptions{Title: "ambi tray shortcut peer", Width: 220, Height: 120}, &recorder{})
	onMain(t, func() {
		w.Activate()
		activateApp(gui.nsApp)
	})
	waitFor(t, "peer frontmost", 5*time.Second, func() bool {
		var ok bool
		onMain(t, func() {
			ok = frontmostPID() == os.Getpid() && sendBool(gui.nsApp, "isActive")
		})
		return ok
	})
	fmt.Println("PEER_READY")
	done := make(chan struct{})
	go func() {
		sc := bufio.NewScanner(os.Stdin)
		for sc.Scan() {
		}
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(20 * time.Second):
	}
}

func readShortcutQuitCount(path string) int {
	b, err := os.ReadFile(path)
	if err != nil {
		return 0
	}
	n, _ := strconv.Atoi(strings.TrimSpace(string(b)))
	return n
}

var (
	shortcutCGOnce        sync.Once
	cgPreflightPostEvent  func() bool
	cgCreateKeyboardEvent func(source uintptr, virtualKey uint16, keyDown bool) uintptr
	cgEventSetFlags       func(event uintptr, flags uint64)
	cgEventPost           func(tap uint32, event uintptr)
	shortcutCFRelease     func(cf uintptr)
)

func loadShortcutCG() {
	shortcutCGOnce.Do(func() {
		cg, err := purego.Dlopen("/System/Library/Frameworks/CoreGraphics.framework/CoreGraphics", purego.RTLD_NOW|purego.RTLD_GLOBAL)
		if err != nil {
			return
		}
		cf, err := purego.Dlopen("/System/Library/Frameworks/CoreFoundation.framework/CoreFoundation", purego.RTLD_NOW|purego.RTLD_GLOBAL)
		if err != nil {
			return
		}
		if _, err := purego.Dlsym(cg, "CGPreflightPostEventAccess"); err == nil {
			purego.RegisterLibFunc(&cgPreflightPostEvent, cg, "CGPreflightPostEventAccess")
		}
		if _, err := purego.Dlsym(cg, "CGEventCreateKeyboardEvent"); err == nil {
			purego.RegisterLibFunc(&cgCreateKeyboardEvent, cg, "CGEventCreateKeyboardEvent")
			purego.RegisterLibFunc(&cgEventSetFlags, cg, "CGEventSetFlags")
			purego.RegisterLibFunc(&cgEventPost, cg, "CGEventPost")
		}
		if _, err := purego.Dlsym(cf, "CFRelease"); err == nil {
			purego.RegisterLibFunc(&shortcutCFRelease, cf, "CFRelease")
		}
	})
}

func postCGKeyChord(code uint16, flags uint64) bool {
	loadShortcutCG()
	if cgCreateKeyboardEvent == nil || cgEventPost == nil || shortcutCFRelease == nil {
		return false
	}
	if cgPreflightPostEvent != nil && !cgPreflightPostEvent() {
		return false
	}
	const kCGHIDEventTap = 0
	for _, down := range []bool{true, false} {
		ev := cgCreateKeyboardEvent(0, code, down)
		if ev == 0 {
			return false
		}
		cgEventSetFlags(ev, flags)
		cgEventPost(kCGHIDEventTap, ev)
		shortcutCFRelease(ev)
	}
	return true
}

func TestGUITrayShortcuts(t *testing.T) {
	requireVisibleGUI(t)
	appH := &shortcutAppHandler{}
	onMain(t, func() {
		gui.SetAppHandler(appH)
		gui.SetMenus([]platform.Menu{{
			Title: "App",
			Role:  platform.MenuRoleApplication,
			Items: []platform.MenuItem{{Title: "Quit", Key: "mod-q", Role: platform.MenuItemRoleQuit}},
		}}, nil)
	})
	t.Cleanup(func() {
		onMain(t, func() {
			gui.SetMenus(nil, nil)
			gui.SetAppHandler(nil)
		})
	})

	winRec := &recorder{consumeKeys: true}
	w := openWindow(t, platform.WindowOptions{Title: "ambi tray shortcut host", Width: 260, Height: 140}, winRec)
	onMain(t, func() {
		w.Activate()
		activateApp(gui.nsApp)
	})
	waitFor(t, "host window key", 5*time.Second, func() bool {
		var key bool
		onMain(t, func() { key = sendBool(gui.nsApp, "isActive") && send(gui.nsApp, "keyWindow") == w.nsWindow })
		return key
	})

	rec := &trayRecorder{}
	menuSpec := []platform.MenuItem{
		{ID: "k", Title: "Do K", Key: "mod-k"},
		{ID: "off", Title: "Disabled U", Key: "mod-u", Disabled: true},
		{ID: "subparent", Title: "More", Key: "mod-p", Items: []platform.MenuItem{
			{ID: "subparent/s", Title: "Sub S", Key: "mod-s"},
		}},
		{ID: "shiftz", Title: "Shift Z", Key: "mod-shift-z"},
		{ID: "quit", Title: "Quit App", Key: "mod-q", Role: platform.MenuItemRoleQuit},
	}
	tr := openTray(t, platform.TraySpec{Icon: trayIcon(36, 36), Tooltip: "shortcut tray", Menu: menuSpec}, rec)
	waitTrayPlaced(t, tr)

	// 1. Verify native NSMenuItem properties populated by production code.
	var winNum int64
	onMain(t, func() {
		winNum = int64(send(w.nsWindow, "windowNumber"))
		assertItem := func(item objc.ID, wantKey string, wantMask uint64, wantEnabled bool) {
			t.Helper()
			if gotKey := goString(send(item, "keyEquivalent")); gotKey != wantKey {
				t.Errorf("title %q keyEquivalent = %q, want %q", goString(send(item, "title")), gotKey, wantKey)
			}
			if gotMask := uint64(send(item, "keyEquivalentModifierMask")); gotMask != wantMask {
				t.Errorf("title %q modifierMask = %#x, want %#x", goString(send(item, "title")), gotMask, wantMask)
			}
			if gotEnabled := sendBool(item, "isEnabled"); gotEnabled != wantEnabled {
				t.Errorf("title %q enabled = %v, want %v", goString(send(item, "title")), gotEnabled, wantEnabled)
			}
		}
		assertItem(send(tr.menu, "itemAtIndex:", int64(0)), "k", flagCommand, true)
		assertItem(send(tr.menu, "itemAtIndex:", int64(1)), "u", flagCommand, false)
		parentItem := send(tr.menu, "itemAtIndex:", int64(2))
		// AppKit leaves keyEquivalentModifierMask as NSCommandKeyMask by default
		// when keyEquivalent is empty; ignoring Key means empty keyEquivalent.
		if gotKey := goString(send(parentItem, "keyEquivalent")); gotKey != "" {
			t.Errorf("submenu parent keyEquivalent = %q, want empty", gotKey)
		}
		assertItem(send(send(parentItem, "submenu"), "itemAtIndex:", int64(0)), "s", flagCommand, true)
		assertItem(send(tr.menu, "itemAtIndex:", int64(3)), "Z", flagCommand, true)
		quitItem := send(tr.menu, "itemAtIndex:", int64(4))
		assertItem(quitItem, "q", flagCommand, true)
		if send(quitItem, "target") != tr.target || objc.SEL(send(quitItem, "action")) != sel("trayItemSelected:") {
			t.Error("tray quit item with MenuItemRoleQuit did not route through trayItemSelected:")
		}
	})

	clearEvents := func() {
		rec.selected = nil
		appH.reset()
		winRec.get(func() { winRec.keys = nil })
	}

	// 2. While the tray menu is closed, tray key equivalents do not intercept
	// active window shortcuts or double-fire the main menu's Cmd+Q.
	onMain(t, func() {
		clearEvents()
		send(gui.nsApp, "sendEvent:", syntheticKeyEvent(winNum, evKeyDown, 40, "k", flagCommand))
		send(gui.nsApp, "sendEvent:", syntheticKeyEvent(winNum, evKeyDown, 12, "q", flagCommand))
	})
	var keysClosed []platform.KeyEvent
	winRec.get(func() { keysClosed = append([]platform.KeyEvent(nil), winRec.keys...) })
	if len(rec.selected) != 0 {
		t.Errorf("closed tray menu intercepted keys: selected=%v", rec.selected)
	}
	if appH.count() != 1 {
		t.Errorf("closed tray Cmd+Q triggered QuitRequested %d times, want 1 (main menu only)", appH.count())
	}
	if len(keysClosed) != 1 || keysClosed[0].Key != "k" || keysClosed[0].Mods != platform.ModCmd || !keysClosed[0].Down {
		t.Errorf("window keys when tray menu closed = %+v, want [{Down:true Key:k Mods:ModCmd}]", keysClosed)
	}

	// 3. While the tray menu is open, HID CGEvent key chords test native tracking.
	loadShortcutCG()
	if cgPreflightPostEvent == nil || !cgPreflightPostEvent() {
		t.Skip("CGPreflightPostEventAccess is false; skipping HID open-menu key tests")
	}

	rec.onSelect = func(id string) {
		if id == "quit" {
			appH.QuitRequested()
		}
	}

	runOpenMenuCG := func(name string, code uint16, flags uint64, wantAutoClosed bool, wantSelected []string, wantQuits int) {
		t.Helper()
		var opened, autoClosed bool
		onMain(t, func() {
			clearEvents()
			closedByUs := false
			center := send(class("NSNotificationCenter"), "defaultCenter")
			ended := make(chan struct{}, 1)
			block := objc.NewBlock(func(objc.Block, objc.ID) {
				select {
				case ended <- struct{}{}:
				default:
				}
			})
			endTok := send(center, "addObserverForName:object:queue:usingBlock:",
				nsString("NSMenuDidEndTrackingNotification"), tr.menu, objc.ID(0), block)
			block.Release()

			stop := whenMenuOpens(tr.menu, func() {
				opened = true
				if !postCGKeyChord(code, flags) {
					closedByUs = true
					send(tr.menu, "cancelTracking")
					return
				}
				go func() {
					select {
					case <-ended:
					case <-time.After(800 * time.Millisecond):
						gui.Post(func() {
							closedByUs = true
							send(tr.menu, "cancelTracking")
						})
					}
				}()
			})
			send(send(tr.item, "button"), "performClick:", objc.ID(0))
			stop()
			send(center, "removeObserver:", endTok)
			autoClosed = !closedByUs
		})
		onMain(t, func() {})
		if !opened || autoClosed != wantAutoClosed || !slices.Equal(rec.selected, wantSelected) || appH.count() != wantQuits {
			t.Errorf("%s: opened=%v autoClosed=%v selected=%v quits=%d; want opened=true autoClosed=%v selected=%v quits=%d",
				name, opened, autoClosed, rec.selected, appH.count(), wantAutoClosed, wantSelected, wantQuits)
		}
	}

	runOpenMenuCG("active Cmd+K", 40, flagCommand, true, []string{"k"}, 0)
	runOpenMenuCG("active Cmd+Q asks once", 12, flagCommand, true, []string{"quit"}, 1)
	runOpenMenuCG("disabled Cmd+U ignored", 32, flagCommand, false, nil, 0)
	runOpenMenuCG("submenu Cmd+S while parent open", 1, flagCommand, true, []string{"subparent/s"}, 0)

	// Foreground peer process + tray menu Cmd+Q must quit neither the peer nor double-ask self.
	peerFile := filepath.Join(t.TempDir(), "peer_quits.txt")
	cmd := exec.Command(os.Args[0], "-test.run=^TestGUITrayShortcutsPeer$")
	cmd.Env = append(os.Environ(),
		"AMBI_GUI_TESTS=1",
		"AMBI_TRAY_SHORTCUT_PEER=1",
		"AMBI_TRAY_SHORTCUT_PEER_FILE="+peerFile,
	)
	stdinPipe, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdoutPipe, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = stdinPipe.Close()
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	})
	peerReady := make(chan bool, 1)
	go func() {
		sc := bufio.NewScanner(stdoutPipe)
		for sc.Scan() {
			if strings.Contains(sc.Text(), "PEER_READY") {
				peerReady <- true
				return
			}
		}
		peerReady <- false
	}()
	select {
	case ok := <-peerReady:
		if !ok {
			t.Fatal("peer process did not report PEER_READY")
		}
	case <-time.After(10 * time.Second):
		t.Fatal("timed out waiting for peer ready")
	}

	waitFor(t, "peer frontmost", 5*time.Second, func() bool {
		var ok bool
		onMain(t, func() {
			ok = frontmostPID() == cmd.Process.Pid && !sendBool(gui.nsApp, "isActive")
		})
		return ok
	})

	runOpenMenuCG("peer foreground Cmd+Q", 12, flagCommand, true, []string{"quit"}, 1)
	time.Sleep(150 * time.Millisecond)
	if peerQuits := readShortcutQuitCount(peerFile); peerQuits != 0 {
		t.Errorf("peer process received QuitRequested %d times, want 0", peerQuits)
	}

	_ = stdinPipe.Close()
	_ = cmd.Process.Kill()
	_ = cmd.Wait()
	onMain(t, func() {
		w.Activate()
		activateApp(gui.nsApp)
	})
	waitFor(t, "self active again", 5*time.Second, func() bool {
		var ok bool
		onMain(t, func() { ok = sendBool(gui.nsApp, "isActive") })
		return ok
	})

	// Activate: true right-click temporary menu must also honor key equivalents.
	onMain(t, func() {
		tr.Update(platform.TraySpec{Icon: trayIcon(36, 36), Tooltip: "shortcut tray", Menu: menuSpec, Activate: true})
	})
	waitTrayPlaced(t, tr)
	runRightClickCG := func(name string, code uint16, flags uint64, wantSelected []string, wantQuits int) {
		t.Helper()
		var opened, attachedAfter bool
		onMain(t, func() {
			clearEvents()
			rec.activated = 0
			stop := whenMenuOpens(tr.menu, func() {
				opened = true
				postCGKeyChord(code, flags)
			})
			clickTray(tr, evRightDown, evRightUp, 0)
			stop()
			attachedAfter = send(tr.item, "menu") != 0
		})
		onMain(t, func() {})
		if !opened || attachedAfter || rec.activated != 0 || !slices.Equal(rec.selected, wantSelected) || appH.count() != wantQuits {
			t.Errorf("%s: opened=%v attachedAfter=%v activated=%d selected=%v quits=%d",
				name, opened, attachedAfter, rec.activated, rec.selected, appH.count())
		}
	}
	runRightClickCG("Activate right-click Cmd+K", 40, flagCommand, []string{"k"}, 0)
	runRightClickCG("Activate right-click Cmd+Q", 12, flagCommand, []string{"quit"}, 1)
}

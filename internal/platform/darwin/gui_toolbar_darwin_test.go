//go:build darwin && !ios && arm64

package darwin

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"slices"
	"testing"
	"time"

	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"

	"github.com/linuxsong/ambi/internal/platform"
)

type toolbarAXRecorder struct {
	recorder
	onAXAction func(id, action string)
}

func (r *toolbarAXRecorder) AXAction(id, action string) {
	// Run onAXAction before recording the action: onAXAction calls
	// SetAccessibility, which posts flushAccessKit to the main queue. Recording
	// afterward guarantees waitFor/onMain barriers observe the flushed tree.
	if r.onAXAction != nil {
		r.onAXAction(id, action)
	}
	r.recorder.AXAction(id, action)
}

func makeToolbarTestTree(overflowOpen bool) *platform.AXNode {
	children := []*platform.AXNode{
		{
			ID: "tb-h", Role: "toolbar", Label: "Formatting", Orientation: "horizontal",
			Checked: -1, X: 16, Y: 16, W: 380, H: 36,
			Children: []*platform.AXNode{
				{
					ID: "tb-h/pin", Role: "button", Label: "New",
					Checked: -1, X: 16, Y: 19, W: 70, H: 30,
					Actions: []string{"focus", "press"},
				},
				{
					ID: "tb-h/bold", Role: "button", Label: "Bold",
					Checked: 1, X: 90, Y: 19, W: 64, H: 30,
					Actions: []string{"focus", "press", "toggle"},
				},
				{
					ID: "tb-h/overflow", Role: "button", Label: "More options",
					HasPopup: "menu", Expanded: new(overflowOpen), Checked: -1,
					X: 158, Y: 19, W: 30, H: 30,
					Actions: []string{"focus", "press"},
				},
			},
		},
		{
			ID: "tb-v", Role: "toolbar", Label: "Drawing tools", Orientation: "vertical",
			Checked: -1, X: 16, Y: 72, W: 96, H: 140,
			Children: []*platform.AXNode{
				{
					ID: "tb-v/pen", Role: "button", Label: "Pen",
					Checked: -1, X: 16, Y: 72, W: 96, H: 30,
					Actions: []string{"focus", "press"},
				},
				{
					ID: "tb-v/erase", Role: "button", Label: "Erase",
					Checked: -1, X: 16, Y: 106, W: 96, H: 30,
					Actions: []string{"focus", "press"},
				},
			},
		},
	}
	if overflowOpen {
		children = append(children, &platform.AXNode{
			ID: "tb-h/overflow/menu", Role: "menu", Checked: -1,
			X: 158, Y: 53, W: 160, H: 96,
			Children: []*platform.AXNode{
				{
					ID: "tb-h/overflow/menu/export", Role: "menuitem", Label: "Export",
					Checked: -1, X: 159, Y: 58, W: 158, H: 28,
					Actions: []string{"press"},
				},
				{
					ID: "tb-h/overflow/menu/wrap", Role: "menuitemcheckbox", Label: "Word wrap",
					Checked: 1, X: 159, Y: 86, W: 158, H: 28,
					Actions: []string{"press", "toggle"},
				},
				{
					ID: "tb-h/overflow/menu/reset", Role: "menuitem", Label: "Reset toolbar",
					Checked: -1, X: 159, Y: 114, W: 158, H: 28,
					Actions: []string{"press"},
				},
			},
		})
	}
	return &platform.AXNode{
		ID: "root", Role: "window", Checked: -1, W: 440, H: 300,
		Children: children,
	}
}

func collectAccessKitNamedElements(root objc.ID) map[string]objc.ID {
	strCls := class("NSString")
	byName := map[string]objc.ID{}
	var walk func(objc.ID)
	walk = func(parent objc.ID) {
		for _, child := range axArray(send(parent, "accessibilityChildren")) {
			for _, selName := range []string{"accessibilityTitle", "accessibilityLabel", "accessibilityValue"} {
				if v := send(child, selName); v != 0 && sendBool(v, "isKindOfClass:", strCls) {
					if name := goString(v); name != "" {
						byName[name] = child
						break
					}
				}
			}
			walk(child)
		}
	}
	walk(root)
	return byName
}

func TestGUIAccessKitToolbar(t *testing.T) {
	requireVisibleGUIAccessKit(t)
	runGUIToolbarSuite(t, false)
}

func TestGUIAccessibilityNativeToolbar(t *testing.T) {
	t.Setenv("AMBI_ACCESSKIT", "0")
	requireVisibleGUI(t)
	runGUIToolbarSuite(t, true)
}

func runGUIToolbarSuite(t *testing.T, native bool) {
	t.Helper()
	title := fmt.Sprintf("AccessKit Toolbar %d", os.Getpid())
	if native {
		title = fmt.Sprintf("Native AX Toolbar %d", os.Getpid())
	}

	var w *window
	r := &toolbarAXRecorder{}
	r.onAXAction = func(id, action string) {
		if id == "tb-h/overflow" && action == "press" && w != nil {
			w.SetAccessibility(makeToolbarTestTree(true))
		}
	}

	onMain(t, func() {
		pw, err := gui.NewWindow(platform.WindowOptions{Title: title, Width: 440, Height: 300}, r)
		if err != nil {
			t.Errorf("NewWindow: %v", err)
			return
		}
		w = pw.(*window)
		if native && w.accessKit != nil {
			t.Error("expected native NSAccessibility bridge, got active AccessKit")
			return
		}
		if !native && w.accessKit == nil {
			t.Error("expected AccessKit bridge to be active")
			return
		}
		w.SetAccessibility(makeToolbarTestTree(false))
	})
	t.Cleanup(func() {
		if w != nil {
			onMain(t, w.Close)
		}
	})
	if t.Failed() {
		return
	}
	exerciseAccessKitFocus(t, w)

	// 1. In-process NSAccessibility inspection: AXToolbar role, AXOrientation, and overflow menu reachability.
	onMain(t, func() {
		byName := collectAccessKitNamedElements(w.view)
		tbH := byName["Formatting"]
		tbV := byName["Drawing tools"]
		more := byName["More options"]
		if tbH == 0 || tbV == 0 || more == 0 {
			t.Errorf("missing AccessKit toolbar elements: %v", byName)
			return
		}
		if got := goString(send(tbH, "accessibilityRole")); got != "AXToolbar" {
			t.Errorf("horizontal toolbar role = %q, want AXToolbar", got)
		}
		if got := goString(send(tbV, "accessibilityRole")); got != "AXToolbar" {
			t.Errorf("vertical toolbar role = %q, want AXToolbar", got)
		}
		const (
			axOrientVertical   = 1 // NSAccessibilityOrientationVertical
			axOrientHorizontal = 2 // NSAccessibilityOrientationHorizontal
		)
		orientH := int64(send(tbH, "accessibilityOrientation"))
		orientV := int64(send(tbV, "accessibilityOrientation"))
		backend := "accesskit-c"
		if native {
			backend = "native AX"
		}
		t.Logf("%s toolbar accessibilityOrientation orientH=%d orientV=%d", backend, orientH, orientV)
		if orientH != axOrientHorizontal {
			t.Errorf("horizontal toolbar accessibilityOrientation = %d, want %d (NSAccessibilityOrientationHorizontal)", orientH, axOrientHorizontal)
		}
		if orientV != axOrientVertical {
			t.Errorf("vertical toolbar accessibilityOrientation = %d, want %d (NSAccessibilityOrientationVertical)", orientV, axOrientVertical)
		}
		if byName["Export"] != 0 || byName["Word wrap"] != 0 {
			t.Errorf("closed overflow menu items unexpectedly present in AccessKit tree")
		}
		if !sendBool(more, "accessibilityPerformPress") {
			t.Error("More options button rejected accessibilityPerformPress")
		}
	})
	if t.Failed() {
		return
	}

	waitFor(t, "in-process overflow press", 2*time.Second, func() (done bool) {
		r.get(func() { done = slices.Contains(r.axActions, "tb-h/overflow:press") })
		return done
	})

	onMain(t, func() {
		byName := collectAccessKitNamedElements(w.view)
		exportEl := byName["Export"]
		wrapEl := byName["Word wrap"]
		resetEl := byName["Reset toolbar"]
		if exportEl == 0 || wrapEl == 0 || resetEl == 0 {
			t.Errorf("overflow menu items missing after expand: %v", byName)
			return
		}
		if got := goString(send(exportEl, "accessibilityRole")); got != "AXMenuItem" {
			t.Errorf("Export role = %q, want AXMenuItem", got)
		}
		if got := goString(send(wrapEl, "accessibilityRole")); got != "AXMenuItem" {
			t.Errorf("Word wrap role = %q, want AXMenuItem", got)
		}
		if val := send(wrapEl, "accessibilityValue"); val == 0 || int64(send(val, "integerValue")) != 1 {
			t.Errorf("Word wrap AXValue = %#x, want 1", val)
		}
		// Reset back to collapsed before external AXUIElement client test.
		r.get(func() { r.axActions = nil })
		w.SetAccessibility(makeToolbarTestTree(false))
	})
	// Drain flushAccessKit posted by SetAccessibility above before spawning the external client.
	onMain(t, func() {})
	if t.Failed() {
		return
	}

	// 2. External AXUIElement process verification against the live visible window.
	t.Run("AXUIElement", func(t *testing.T) {
		runAccessKitToolbarClient(t, toolbarClientFixture{
			PID:   int32(os.Getpid()),
			Title: title,
		})
		waitFor(t, "external AXUIElement overflow menu activation", 3*time.Second, func() (done bool) {
			r.get(func() {
				done = slices.Equal(r.axActions, []string{"tb-h/overflow:press", "tb-h/overflow/menu/export:press"})
			})
			return done
		})
	})
}

const accessKitToolbarClientEnv = "AMBI_ACCESSKIT_TOOLBAR_AX_FIXTURE"

type toolbarClientFixture struct {
	PID   int32
	Title string
}

func runAccessKitToolbarClient(t *testing.T, fixture toolbarClientFixture) {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(fixture)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, exe, "-test.run=^TestAccessKitToolbarClientProcess$", "-test.v")
	cmd.Env = append(os.Environ(), "AMBI_GUI_TESTS=0", accessKitToolbarClientEnv+"="+string(data))
	output, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("external toolbar AX client: %v\n%s", err, output)
	}
	if bytes.Contains(output, []byte("--- SKIP: TestAccessKitToolbarClientProcess")) {
		t.Skipf("external toolbar AX client skipped\n%s", output)
	}
	t.Logf("external toolbar AX client\n%s", output)
}

func TestAccessKitToolbarClientProcess(t *testing.T) {
	data := os.Getenv(accessKitToolbarClientEnv)
	if data == "" {
		t.Skip("only run by the AccessKit toolbar GUI fixture")
	}
	var fixture toolbarClientFixture
	if err := json.Unmarshal([]byte(data), &fixture); err != nil {
		t.Fatal(err)
	}
	if fixture.PID != int32(os.Getppid()) {
		t.Fatal("the accessibility client target is not its test parent")
	}
	if err := loadRuntime(); err != nil {
		t.Fatal(err)
	}
	lib, err := purego.Dlopen("/System/Library/Frameworks/ApplicationServices.framework/ApplicationServices", purego.RTLD_LAZY|purego.RTLD_LOCAL)
	if err != nil {
		t.Fatal(err)
	}
	cf, err := purego.Dlopen("/System/Library/Frameworks/CoreFoundation.framework/CoreFoundation", purego.RTLD_LAZY|purego.RTLD_LOCAL)
	if err != nil {
		t.Fatal(err)
	}
	var trusted func() bool
	var createApp func(int32) objc.ID
	var copyAttr func(objc.ID, objc.ID, *objc.ID) int32
	var perform func(objc.ID, objc.ID) int32
	var setTimeout func(objc.ID, float32) int32
	var release func(objc.ID)
	purego.RegisterLibFunc(&trusted, lib, "AXIsProcessTrusted")
	if !trusted() {
		t.Skip("the macOS accessibility client is not authorized")
	}
	purego.RegisterLibFunc(&createApp, lib, "AXUIElementCreateApplication")
	purego.RegisterLibFunc(&copyAttr, lib, "AXUIElementCopyAttributeValue")
	purego.RegisterLibFunc(&perform, lib, "AXUIElementPerformAction")
	purego.RegisterLibFunc(&setTimeout, lib, "AXUIElementSetMessagingTimeout")
	purego.RegisterLibFunc(&release, cf, "CFRelease")

	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	pool := send(class("NSAutoreleasePool"), "new")
	defer send(pool, "drain")

	owned := make([]objc.ID, 0, 64)
	defer func() {
		for _, value := range owned {
			release(value)
		}
	}()
	app := createApp(fixture.PID)
	defer release(app)
	if status := setTimeout(app, 2); status != 0 {
		t.Fatalf("AXUIElementSetMessagingTimeout: %d", status)
	}
	attribute := func(el objc.ID, name string) objc.ID {
		var value objc.ID
		if el != 0 && copyAttr(el, nsString(name), &value) == 0 && value != 0 {
			owned = append(owned, value)
			return value
		}
		return 0
	}

	var win objc.ID
	deadline := time.Now().Add(4 * time.Second)
	for win == 0 {
		if windows := attribute(app, "AXWindows"); windows != 0 {
			for _, candidate := range axArray(windows) {
				if goString(attribute(candidate, "AXTitle")) == fixture.Title {
					win = candidate
					break
				}
			}
		}
		if win != 0 || time.Now().After(deadline) {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if win == 0 {
		t.Fatalf("AXWindows did not contain %q", fixture.Title)
	}

	findByRoleAndName := func(root objc.ID, role, wantName string) objc.ID {
		var walk func(objc.ID) objc.ID
		walk = func(parent objc.ID) objc.ID {
			for _, child := range axArray(attribute(parent, "AXChildren")) {
				childRole := goString(attribute(child, "AXRole"))
				names := []string{
					goString(attribute(child, "AXTitle")),
					goString(attribute(child, "AXDescription")),
					goString(attribute(child, "AXLabel")),
				}
				if childRole == role && slices.Contains(names, wantName) {
					return child
				}
				if match := walk(child); match != 0 {
					return match
				}
			}
			return 0
		}
		return walk(root)
	}

	tbH := findByRoleAndName(win, "AXToolbar", "Formatting")
	tbV := findByRoleAndName(win, "AXToolbar", "Drawing tools")
	more := findByRoleAndName(win, "AXButton", "More options")
	if tbH == 0 || tbV == 0 || more == 0 {
		t.Fatalf("external AX tree missing toolbars or overflow button: tbH=%#x tbV=%#x more=%#x", tbH, tbV, more)
	}
	orientH := goString(attribute(tbH, "AXOrientation"))
	orientV := goString(attribute(tbV, "AXOrientation"))
	t.Logf("external AXUIElement toolbar orientations: horiz=%q vert=%q", orientH, orientV)
	if orientH != "AXHorizontalOrientation" {
		t.Errorf("external horizontal toolbar AXOrientation = %q, want AXHorizontalOrientation", orientH)
	}
	if orientV != "AXVerticalOrientation" {
		t.Errorf("external vertical toolbar AXOrientation = %q, want AXVerticalOrientation", orientV)
	}
	if findByRoleAndName(tbH, "AXButton", "New") == 0 || findByRoleAndName(tbH, "AXCheckBox", "Bold") == 0 {
		t.Error("external horizontal toolbar missing child buttons")
	}
	if findByRoleAndName(tbV, "AXButton", "Pen") == 0 || findByRoleAndName(tbV, "AXButton", "Erase") == 0 {
		t.Error("external vertical toolbar missing child buttons")
	}
	if findByRoleAndName(win, "AXMenuItem", "Export") != 0 {
		t.Fatal("Export menu item present externally before expanding overflow button")
	}
	if status := perform(more, nsString("AXPress")); status != 0 {
		t.Fatalf("AXPress on More options: %d", status)
	}

	var findByRole func(objc.ID, string) objc.ID
	findByRole = func(parent objc.ID, role string) objc.ID {
		for _, child := range axArray(attribute(parent, "AXChildren")) {
			if goString(attribute(child, "AXRole")) == role {
				return child
			}
			if match := findByRole(child, role); match != 0 {
				return match
			}
		}
		return 0
	}

	var menuEl, exportEl, wrapEl, resetEl objc.ID
	menuDeadline := time.Now().Add(4 * time.Second)
	for {
		menuEl = findByRole(win, "AXMenu")
		if menuEl != 0 {
			exportEl = findByRoleAndName(menuEl, "AXMenuItem", "Export")
			wrapEl = findByRoleAndName(menuEl, "AXMenuItem", "Word wrap")
			resetEl = findByRoleAndName(menuEl, "AXMenuItem", "Reset toolbar")
		}
		if menuEl != 0 && exportEl != 0 && wrapEl != 0 && resetEl != 0 {
			break
		}
		if time.Now().After(menuDeadline) {
			t.Fatalf("external overflow menu items never became reachable: menu=%#x export=%#x wrap=%#x reset=%#x", menuEl, exportEl, wrapEl, resetEl)
		}
		time.Sleep(25 * time.Millisecond)
	}
	if val := attribute(wrapEl, "AXValue"); val == 0 || int64(send(val, "integerValue")) != 1 {
		t.Errorf("external Word wrap AXValue = %#x, want 1", val)
	}
	if status := perform(exportEl, nsString("AXPress")); status != 0 {
		t.Fatalf("AXPress on Export overflow item: %d", status)
	}
}

func TestGUIAccessibilityToolbar(t *testing.T) {
	t.Setenv("AMBI_ACCESSKIT", "0")
	requireGUI(t)

	rec := &recorder{}
	w := openWindow(t, platform.WindowOptions{Title: "ambi toolbar native AX", Width: 440, Height: 300, Hidden: true}, rec)

	onMain(t, func() {
		if w.accessKit != nil {
			t.Error("expected built-in frozen darwin AX bridge, got active AccessKit")
			return
		}
		publishAXNow(w, makeToolbarTestTree(false))

		tbHInfo := w.ax.nodes[axKey{id: "tb-h"}]
		tbVInfo := w.ax.nodes[axKey{id: "tb-v"}]
		pinInfo := w.ax.nodes[axKey{id: "tb-h/pin"}]
		boldInfo := w.ax.nodes[axKey{id: "tb-h/bold"}]
		moreInfo := w.ax.nodes[axKey{id: "tb-h/overflow"}]
		if tbHInfo == nil || tbVInfo == nil || pinInfo == nil || boldInfo == nil || moreInfo == nil {
			t.Errorf("missing native AX toolbar entries: tbH=%v tbV=%v pin=%v bold=%v more=%v", tbHInfo, tbVInfo, pinInfo, boldInfo, moreInfo)
			return
		}
		tbH, tbV, pin, bold, more := tbHInfo.el, tbVInfo.el, pinInfo.el, boldInfo.el, moreInfo.el
		if tbH == 0 || tbV == 0 || pin == 0 || bold == 0 || more == 0 {
			t.Error("missing native AX toolbar elements")
			return
		}

		if got := goString(send(tbH, "accessibilityRole")); got != "AXToolbar" {
			t.Errorf("native bridge horizontal toolbar role = %q, want AXToolbar", got)
		}
		if got := goString(send(tbV, "accessibilityRole")); got != "AXToolbar" {
			t.Errorf("native bridge vertical toolbar role = %q, want AXToolbar", got)
		}
		if got := int64(send(tbH, "accessibilityOrientation")); got != 2 {
			t.Errorf("native bridge horizontal toolbar orientation = %d, want 2", got)
		}
		if got := int64(send(tbV, "accessibilityOrientation")); got != 1 {
			t.Errorf("native bridge vertical toolbar orientation = %d, want 1", got)
		}
		if got := goString(send(tbH, "accessibilityLabel")); got != "Formatting" {
			t.Errorf("tbH label = %q, want Formatting", got)
		}
		if got := goString(send(tbV, "accessibilityLabel")); got != "Drawing tools" {
			t.Errorf("tbV label = %q, want Drawing tools", got)
		}
		if got := goString(send(pin, "accessibilityRole")); got != "AXButton" {
			t.Errorf("pin role = %q, want AXButton", got)
		}
		if got := goString(send(bold, "accessibilityRole")); got != "AXCheckBox" {
			t.Errorf("bold role = %q, want AXCheckBox", got)
		}
		if got := goString(send(more, "accessibilityRole")); got != "AXButton" {
			t.Errorf("more role = %q, want AXButton", got)
		}
		if sendBool(more, "isAccessibilityExpanded") {
			t.Error("collapsed overflow button isAccessibilityExpanded = true, want false")
		}
		if !sendBool(more, "accessibilityPerformPress") {
			t.Error("overflow button accessibilityPerformPress returned false")
		}
	})
	if t.Failed() {
		return
	}

	onMain(t, func() {}) // drain posted AX actions
	rec.get(func() {
		if !slices.Equal(rec.axActions, []string{"tb-h/overflow:press"}) {
			t.Errorf("posted actions after overflow press = %v, want [tb-h/overflow:press]", rec.axActions)
		}
		rec.axActions = nil
	})

	onMain(t, func() {
		publishAXNow(w, makeToolbarTestTree(true))
		moreInfo := w.ax.nodes[axKey{id: "tb-h/overflow"}]
		if moreInfo == nil || moreInfo.el == 0 {
			t.Error("overflow button missing after expand in native AX bridge")
			return
		}
		if !sendBool(moreInfo.el, "isAccessibilityExpanded") {
			t.Error("expanded overflow button isAccessibilityExpanded = false, want true")
		}
		menuInfo := w.ax.nodes[axKey{id: "tb-h/overflow/menu"}]
		exportInfo := w.ax.nodes[axKey{id: "tb-h/overflow/menu/export"}]
		wrapInfo := w.ax.nodes[axKey{id: "tb-h/overflow/menu/wrap"}]
		if menuInfo == nil || exportInfo == nil || wrapInfo == nil {
			t.Errorf("missing expanded overflow menu nodes in native AX bridge: menu=%v export=%v wrap=%v", menuInfo, exportInfo, wrapInfo)
			return
		}
		if got := goString(send(menuInfo.el, "accessibilityRole")); got != "AXMenu" {
			t.Errorf("overflow menu role = %q, want AXMenu", got)
		}
		if got := goString(send(exportInfo.el, "accessibilityRole")); got != "AXMenuItem" {
			t.Errorf("export item role = %q, want AXMenuItem", got)
		}
		if got := goString(send(wrapInfo.el, "accessibilityRole")); got != "AXMenuItem" {
			t.Errorf("wrap item role = %q, want AXMenuItem", got)
		}
		if val := send(wrapInfo.el, "accessibilityValue"); val == 0 || int64(send(val, "integerValue")) != 1 {
			t.Errorf("wrap item AXValue = %#x, want 1", val)
		}
		if !sendBool(exportInfo.el, "accessibilityPerformPress") {
			t.Error("export item accessibilityPerformPress returned false")
		}
	})
	if t.Failed() {
		return
	}

	onMain(t, func() {}) // drain posted AX actions
	rec.get(func() {
		if !slices.Equal(rec.axActions, []string{"tb-h/overflow/menu/export:press"}) {
			t.Errorf("posted actions after export press = %v, want [tb-h/overflow/menu/export:press]", rec.axActions)
		}
	})

	onMain(t, func() {
		publishAXNow(w, makeToolbarTestTree(false))
		moreInfo := w.ax.nodes[axKey{id: "tb-h/overflow"}]
		if moreInfo == nil || moreInfo.el == 0 {
			t.Errorf("overflow button missing after recollapse in native AX bridge: %v", moreInfo)
			return
		}
		if sendBool(moreInfo.el, "isAccessibilityExpanded") {
			t.Error("recollapsed overflow button isAccessibilityExpanded = true, want false")
		}
		if w.ax.nodes[axKey{id: "tb-h/overflow/menu"}] != nil || w.ax.nodes[axKey{id: "tb-h/overflow/menu/export"}] != nil {
			t.Error("recollapsed overflow menu remained in native AX nodes")
		}
	})
}

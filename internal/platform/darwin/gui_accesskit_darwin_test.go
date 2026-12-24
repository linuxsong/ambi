//go:build darwin && !ios && arm64

package darwin

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
	"unsafe"

	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"

	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/platform/accesskit"
)

type accessKitRecorder struct {
	recorder
	text platform.AccessibleText // UI thread only
}

func (r *accessKitRecorder) TextLines(id string) (platform.AccessibleText, bool) {
	return r.text, r.text.ID == id
}

func (r *accessKitRecorder) AXTextTarget(id string) bool { return id == r.text.ID }

func (r *accessKitRecorder) TextState() (platform.TextState, bool) {
	return platform.TextState{Text: r.text.Text, SelStart: min(r.text.Anchor, r.text.Caret),
		SelEnd: max(r.text.Anchor, r.text.Caret), MarkStart: -1, MarkEnd: -1}, true
}

func (r *accessKitRecorder) SelectText(anchor, caret int) {
	r.recorder.SelectText(anchor, caret)
	r.text.Anchor, r.text.Caret = anchor, caret
}

func requireGUIAccessKit(t *testing.T) {
	t.Helper()
	requireGUI(t)
	requireAccessKit(t)
}

func requireVisibleGUIAccessKit(t *testing.T) {
	t.Helper()
	requireVisibleGUI(t)
	requireAccessKit(t)
}

func requireAccessKit(t *testing.T) {
	t.Helper()
	if _, err := accesskit.Load(); err != nil {
		if os.Getenv("AMBI_ACCESSKIT_LIB") != "" {
			t.Fatal(err)
		}
		t.Skipf("an installed AccessKit library is required: %v", err)
	}
	t.Setenv("AMBI_ACCESSKIT", "1")
}

func useDefaultAccessibility(t *testing.T) {
	t.Helper()
	t.Setenv("AMBI_ACCESSKIT", "")
	if err := os.Unsetenv("AMBI_ACCESSKIT"); err != nil {
		t.Fatal(err)
	}
}

func TestGUIAccessKitFallback(t *testing.T) {
	requireGUI(t)
	origLog := log.Writer()
	var logBuf bytes.Buffer
	log.SetOutput(&logBuf)
	t.Cleanup(func() { log.SetOutput(origLog) })

	missingLib := filepath.Join(t.TempDir(), "missing.dylib")
	for _, tc := range []struct {
		name     string
		unset    bool
		envValue string
		wantLog  bool
	}{
		{name: "default_unset", unset: true, wantLog: false},
		{name: "explicit_disabled", envValue: "0", wantLog: false},
		{name: "explicit_enabled_missing", envValue: "1", wantLog: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.unset {
				useDefaultAccessibility(t)
			} else {
				t.Setenv("AMBI_ACCESSKIT", tc.envValue)
			}
			t.Setenv("AMBI_ACCESSKIT_LIB", missingLib)
			logBuf.Reset()
			accessKitFallbackOnce = sync.Once{}

			w := openWindow(t, platform.WindowOptions{Title: "AccessKit " + tc.name, Hidden: true}, &recorder{})
			onMain(t, func() {
				if w.accessKit != nil || w.view.Class() != clsView || w.PublishesAccessibility() {
					t.Errorf("%s: accessKit=%v view=%v publishes=%v, want nil/clsView/false before first query",
						tc.name, w.accessKit, w.view.Class(), w.PublishesAccessibility())
				}
				w.SetAccessibility(&platform.AXNode{Role: "window", Children: []*platform.AXNode{
					{ID: "button", Role: "button", Checked: -1, Actions: []string{"press"}},
				}})
				if w.PublishesAccessibility() {
					t.Errorf("%s: activated on SetAccessibility before any query", tc.name)
				}
				kids := axArray(send(w.view, "accessibilityChildren"))
				if !w.PublishesAccessibility() || len(kids) != 1 || kids[0].Class() != clsAXElement {
					t.Errorf("%s: did not lazily activate built-in accessibility tree: publishes=%v kids=%v",
						tc.name, w.PublishesAccessibility(), kids)
				}
			})
			gotLog := strings.Contains(logBuf.String(), "darwin: AccessKit unavailable")
			if gotLog != tc.wantLog {
				t.Errorf("%s: fallback log emitted=%v, want %v (log=%q)", tc.name, gotLog, tc.wantLog, logBuf.String())
			}
		})
	}
}

func TestGUIAccessKit(t *testing.T) {
	requireVisibleGUIAccessKit(t)
	runGUIAXSuite(t, false)
}

func TestGUIAccessibilityNative(t *testing.T) {
	useDefaultAccessibility(t)
	requireVisibleGUI(t)
	runGUIAXSuite(t, true)
}

func runGUIAXSuite(t *testing.T, native bool) {
	t.Helper()
	title := "AccessKit trial controls"
	if native {
		title = "Native AX controls"
	}
	r := &accessKitRecorder{text: platform.AccessibleText{
		ID: "notes", Text: "ab\ncd", Anchor: 1, Caret: 4,
		Lines: []platform.TextLine{
			{Start: 0, End: 3, X: 21, Y: 56, Width: 20, Height: 18,
				Clusters: []int{1, 1, 1}, WordStarts: []int{0}, ClusterX: []float32{21, 31, 41}, ClusterWidth: []float32{10, 10, 0}},
			{Start: 3, End: 5, X: 21, Y: 74, Width: 20, Height: 18,
				Clusters: []int{1, 1}, WordStarts: []int{0}, ClusterX: []float32{21, 31}, ClusterWidth: []float32{10, 10}},
		},
	}}
	var w *window
	var expectedFrame nsRect
	button := &platform.AXNode{ID: "apply", Role: "button", Label: "Apply", Checked: -1,
		X: 12, Y: 16, W: 80, H: 26, Actions: []string{"press"}}
	notes := &platform.AXNode{ID: "notes", Role: "textfield", Label: "Notes", Value: r.text.Text, Checked: -1,
		X: 20, Y: 52, W: 140, H: 70, Focused: true, Multiline: true, Actions: []string{"focus", "set_value"}}
	root := &platform.AXNode{ID: "root", Role: "window", Label: title, Checked: -1, W: 320, H: 240,
		Children: []*platform.AXNode{button, notes}}
	onMain(t, func() {
		var err error
		w, err = newWindow(gui, platform.WindowOptions{Title: title, Width: 320, Height: 240}, r)
		if err != nil {
			panic(err)
		}
		if native && w.accessKit != nil {
			t.Errorf("native backend was not selected exclusively")
		} else if !native && w.accessKit == nil {
			t.Errorf("trial backend was not selected exclusively")
		}
		w.SetAccessibility(root)
		w.SetTextInput(&platform.TextInput{ID: notes.ID})
		vp := nsRect{Origin: nsPoint{X: 12, Y: 16}, Size: nsSize{W: 80, H: 26}}
		expectedFrame = msgRectToRect(w.nsWindow, sel("convertRectToScreen:"),
			msgConvRect(w.view, sel("convertRect:toView:"), vp, 0))
	})
	t.Cleanup(func() { onMain(t, w.Close) })
	if t.Failed() {
		return
	}
	waitForKeyWindow(t, w)
	onMain(t, func() {
		b := axElementWithRole(w.view, "AXButton")
		n := axElementWithRole(w.view, "AXTextArea")
		if b == 0 || n == 0 {
			t.Errorf("adapter did not publish the button and text field")
			return
		}
		if got := goString(send(b, "accessibilityTitle")); got != "Apply" {
			t.Errorf("button name = %q", got)
		}
		if got := msgRect(b, sel("accessibilityFrame")); got != expectedFrame {
			t.Errorf("button frame = %+v, want %+v", got, expectedFrame)
		}
		point := expectedFrame.Origin
		point.X += 8.25
		point.Y += 9.75
		if got := send(w.view, "accessibilityHitTest:", point); got != b {
			t.Errorf("hit test at %+v = %#x, want button %#x", point, got, b)
		}
		if got := send(w.view, "accessibilityFocusedUIElement"); got != n {
			t.Errorf("focused element = %#x, want Notes %#x", got, n)
		}
		if got := goString(send(n, "accessibilityValue")); got != "ab\ncd" {
			t.Errorf("Notes value = %q", got)
		}
		if got := msgRange(n, sel("accessibilitySelectedTextRange")); got != (nsRange{Location: 1, Length: 3}) {
			t.Errorf("Notes selected range = %+v", got)
		}
		if got := goString(send(n, "accessibilityStringForRange:", nsRange{Location: 1, Length: 3})); got != "b\nc" {
			t.Errorf("Notes string for range = %q", got)
		}
		if !sendBool(b, "accessibilityPerformPress") {
			t.Errorf("button did not accept a press")
		}
		if len(r.axActions) != 0 {
			t.Errorf("action ran synchronously from the accessibility callback: %q", r.axActions)
		}
	})
	onMain(t, func() {
		if !slices.Equal(r.axActions, []string{"apply:press"}) {
			t.Errorf("posted actions = %q", r.axActions)
		}
		changed := *button
		changed.Label = "Save"
		next := *root
		next.Children = []*platform.AXNode{&changed, notes}
		r.onFrame = func() {
			w.SetAccessibility(&next)
			if el := axElementWithRole(w.view, "AXButton"); goString(send(el, "accessibilityTitle")) != "Apply" {
				t.Errorf("frame handler observed its pending accessibility update")
			}
		}
		w.frameRequested = true
		w.runFrame()
		r.onFrame = nil
	})
	onMain(t, func() {
		el := axElementWithRole(w.view, "AXButton")
		if got := goString(send(el, "accessibilityTitle")); got != "Save" {
			t.Errorf("button name after the event-loop update = %q", got)
		}
	})
	t.Run("AXUIElement", func(t *testing.T) {
		var primaryHeight float64
		onMain(t, func() {
			primary := send(send(class("NSScreen"), "screens"), "firstObject")
			primaryHeight = msgRect(primary, sel("frame")).Size.H
		})
		runAccessKitClient(t, accessKitClientFixture{
			PID: int32(os.Getpid()), Title: title, Frame: expectedFrame, PrimaryHeight: primaryHeight,
		})
		waitFor(t, "external selection and press actions", 3*time.Second, func() (done bool) {
			onMain(t, func() {
				done = r.text.Anchor == 3 && r.text.Caret == 5 &&
					slices.Equal(r.axActions, []string{"apply:press", "apply:press"})
			})
			return done
		})
	})
}

// Only hidden adapter fixtures inject focus. Visible windows must become key.
func exerciseAccessKitFocus(t *testing.T, w *window) {
	t.Helper()
	var hidden bool
	onMain(t, func() {
		hidden = w.hidden
		if hidden {
			w.reportFocus(true)
		}
	})
	if !hidden {
		waitForKeyWindow(t, w)
	}
}

func axElementWithRole(parent objc.ID, role string) objc.ID {
	for _, child := range axArray(send(parent, "accessibilityChildren")) {
		if goString(send(child, "accessibilityRole")) == role {
			return child
		}
		if node := axElementWithRole(child, role); node != 0 {
			return node
		}
	}
	return 0
}

func TestGUIAccessKitWebView(t *testing.T) {
	requireGUIAccessKit(t)
	w := openWindow(t, platform.WindowOptions{Title: "AccessKit with WebView", Width: 320, Height: 240, Hidden: true}, &recorder{})
	f := platform.Rect{X: 100, Y: 60, W: 180, H: 160}
	spec := platform.HostSpec{ID: "web", Kind: platform.HostWebView, Mode: platform.HostLive, Focus: true,
		Rect: f, Clip: platform.Rect{X: 130, Y: 60, W: 150, H: 160}, Config: platform.WebViewConfig{Ephemeral: true}}
	onMain(t, func() {
		w.SetAccessibility(&platform.AXNode{ID: "root", Role: "window", Checked: -1, W: 320, H: 240, Children: []*platform.AXNode{
			{ID: "button", Role: "button", Label: "Under WebView", Checked: -1, Focused: true,
				X: 100, Y: 60, W: 180, H: 160, Actions: []string{"focus", "press"}},
			{ID: "web", Role: "webview", Checked: -1},
		}})
		w.SyncHosts([]platform.HostSpec{spec})
	})
	exerciseAccessKitFocus(t, w)
	onMain(t, func() {
		h := w.webHosts["web"]
		button := axElementWithRole(w.view, "AXButton")
		children := axArray(send(w.view, "accessibilityChildren"))
		if h == nil || button == 0 || len(children) < 2 || children[len(children)-1] != h.view {
			t.Errorf("live WebView was not appended after the AccessKit children")
			return
		}
		toScreen := func(x float64) nsPoint {
			point := msgConvPoint(w.view, sel("convertPoint:toView:"), nsPoint{X: x, Y: 90}, 0)
			return msgPointToPt(w.nsWindow, sel("convertPointToScreen:"), point)
		}
		if got := send(w.view, "accessibilityHitTest:", toScreen(110)); got != button {
			t.Errorf("hit outside the WebView clip = %#x, want button %#x", got, button)
		}
		point := toScreen(180)
		native := send(h.view, "accessibilityHitTest:", point)
		if native == 0 {
			native = h.view
		}
		if got := send(w.view, "accessibilityHitTest:", point); got != native || got == button {
			t.Errorf("hit inside the WebView clip = %#x, want native result %#x", got, native)
		}
		if got := send(w.view, "accessibilityFocusedUIElement"); got != h.view {
			t.Errorf("focus in the web content = %#x, want WebView %#x", got, h.view)
		}
		spec.Focus = false
		spec.Mode = platform.HostHidden
		w.SyncHosts([]platform.HostSpec{spec})
		if slices.Contains(axArray(send(w.view, "accessibilityChildren")), h.view) {
			t.Errorf("hidden WebView remains in the accessibility children")
		}
	})
	onMain(t, func() {
		button := axElementWithRole(w.view, "AXButton")
		if got := send(w.view, "accessibilityFocusedUIElement"); got != button || button == 0 {
			t.Errorf("focus after returning from the WebView = %#x, want button %#x (view first responder %v, key reported %v)",
				got, button, w.viewFocused(), w.focusReported)
		}
	})
}

const accessKitClientFixtureEnv = "AMBI_ACCESSKIT_TEST_AX_FIXTURE"

type accessKitClientFixture struct {
	PID           int32
	Title         string
	Frame         nsRect
	PrimaryHeight float64
}

// runAccessKitClient runs the system client in a separate process. AppKit
// dispatches same-process AX requests on the calling thread, bypassing the
// main thread and the normal accessibility server dispatch.
func runAccessKitClient(t *testing.T, fixture accessKitClientFixture) {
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
	cmd := exec.CommandContext(ctx, exe, "-test.run=^TestAccessKitClientProcess$", "-test.v")
	cmd.Env = append(os.Environ(), "AMBI_GUI_TESTS=0", accessKitClientFixtureEnv+"="+string(data))
	output, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("external AX client: %v\n%s", err, output)
	}
	if bytes.Contains(output, []byte("--- SKIP: TestAccessKitClientProcess")) {
		t.Skipf("external AX client skipped\n%s", output)
	}
	t.Logf("external AX client\n%s", output)
}

func TestAccessKitClientProcess(t *testing.T) {
	data := os.Getenv(accessKitClientFixtureEnv)
	if data == "" {
		t.Skip("only run by the AccessKit GUI fixture")
	}
	var fixture accessKitClientFixture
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
	var copyParam func(objc.ID, objc.ID, objc.ID, *objc.ID) int32
	var setAttr func(objc.ID, objc.ID, objc.ID) int32
	var perform func(objc.ID, objc.ID) int32
	var setTimeout func(objc.ID, float32) int32
	var valueCreate func(uint32, unsafe.Pointer) objc.ID
	var valueGet func(objc.ID, uint32, unsafe.Pointer) bool
	var release func(objc.ID)
	purego.RegisterLibFunc(&trusted, lib, "AXIsProcessTrusted")
	if !trusted() {
		t.Skip("the macOS accessibility client is not authorized")
	}
	purego.RegisterLibFunc(&createApp, lib, "AXUIElementCreateApplication")
	purego.RegisterLibFunc(&copyAttr, lib, "AXUIElementCopyAttributeValue")
	purego.RegisterLibFunc(&copyParam, lib, "AXUIElementCopyParameterizedAttributeValue")
	purego.RegisterLibFunc(&setAttr, lib, "AXUIElementSetAttributeValue")
	purego.RegisterLibFunc(&perform, lib, "AXUIElementPerformAction")
	purego.RegisterLibFunc(&setTimeout, lib, "AXUIElementSetMessagingTimeout")
	purego.RegisterLibFunc(&valueCreate, lib, "AXValueCreate")
	purego.RegisterLibFunc(&valueGet, lib, "AXValueGetValue")
	purego.RegisterLibFunc(&release, cf, "CFRelease")

	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	defer send(send(class("NSAutoreleasePool"), "new"), "drain")
	app := createApp(fixture.PID)
	defer release(app)
	if status := setTimeout(app, 2); status != 0 {
		t.Fatalf("AXUIElementSetMessagingTimeout: %d", status)
	}
	var owned []objc.ID
	defer func() {
		for _, value := range owned {
			release(value)
		}
	}()
	attribute := func(el objc.ID, name string) objc.ID {
		var value objc.ID
		if el != 0 && copyAttr(el, nsString(name), &value) == 0 && value != 0 {
			owned = append(owned, value)
			return value
		}
		return 0
	}
	var win objc.ID
	var windows objc.ID
	if status := copyAttr(app, nsString("AXWindows"), &windows); status != 0 {
		t.Fatalf("AXWindows: %d", status)
	}
	defer release(windows)
	for _, candidate := range axArray(windows) {
		if goString(attribute(candidate, "AXTitle")) == fixture.Title {
			win = candidate
			break
		}
	}
	if win == 0 {
		t.Fatal("AXWindows did not contain the trial window")
	}
	const (
		axValuePoint = 1
		axValueSize  = 2
		axValueRange = 4
	)
	var visited []string
	var find func(objc.ID, string, string) objc.ID
	find = func(parent objc.ID, role, wantName string) objc.ID {
		for _, child := range axArray(attribute(parent, "AXChildren")) {
			childRole := goString(attribute(child, "AXRole"))
			childTitle := goString(attribute(child, "AXTitle"))
			childDesc := goString(attribute(child, "AXDescription"))
			visited = append(visited, fmt.Sprintf("%s title=%q desc=%q", childRole, childTitle, childDesc))
			if childRole == role && (childTitle == wantName || childDesc == wantName) {
				return child
			}
			if node := find(child, role, wantName); node != 0 {
				return node
			}
		}
		return 0
	}
	button := find(win, "AXButton", "Save")
	notes := find(win, "AXTextArea", "Notes")
	if button == 0 || notes == 0 {
		t.Fatalf("AXUIElement could not read the trial window's Save button and Notes text area (window %q, children %v)", goString(attribute(win, "AXTitle")), visited)
	}
	if got := goString(attribute(notes, "AXValue")); got != "ab\ncd" {
		t.Errorf("external Notes value = %q", got)
	}
	focus := attribute(app, "AXFocusedUIElement")
	focusName := goString(attribute(focus, "AXTitle"))
	if focusName == "" {
		focusName = goString(attribute(focus, "AXDescription"))
	}
	if role := goString(attribute(focus, "AXRole")); focusName != "Notes" || role != "AXTextArea" {
		t.Errorf("external focus = %q %q, want Notes AXTextArea", focusName, role)
	}
	var pos nsPoint
	var size nsSize
	readValue := func(el objc.ID, name string, kind uint32, out unsafe.Pointer) bool {
		value := attribute(el, name)
		return value != 0 && valueGet(value, kind, out)
	}
	posOK := readValue(button, "AXPosition", axValuePoint, unsafe.Pointer(&pos))
	sizeOK := readValue(button, "AXSize", axValueSize, unsafe.Pointer(&size))
	// AXUIElement reports global top-left screen coordinates. AppKit's
	// accessibilityFrame is bottom-left, relative to the primary screen.
	expectedFrame := fixture.Frame
	wantY := fixture.PrimaryHeight - expectedFrame.Origin.Y - expectedFrame.Size.H
	if !posOK || !sizeOK || math.Abs(pos.X-expectedFrame.Origin.X) > 1 ||
		math.Abs(pos.Y-wantY) > 1 || size != expectedFrame.Size {
		t.Errorf("external button bounds = %+v %+v, want x=%g y=%g size=%+v", pos, size, expectedFrame.Origin.X, wantY, expectedFrame.Size)
	}
	var selected nsRange
	if !readValue(notes, "AXSelectedTextRange", axValueRange, unsafe.Pointer(&selected)) ||
		selected != (nsRange{Location: 1, Length: 3}) {
		t.Errorf("external selected range = %+v", selected)
	}
	rangeValue := valueCreate(axValueRange, unsafe.Pointer(&nsRange{Location: 3, Length: 2}))
	defer release(rangeValue)
	var text objc.ID
	if status := copyParam(notes, nsString("AXStringForRange"), rangeValue, &text); status != 0 {
		t.Errorf("AXStringForRange: %d", status)
	} else {
		if got := goString(text); got != "cd" {
			t.Errorf("external string for range = %q", got)
		}
		release(text)
	}
	if status := setAttr(notes, nsString("AXSelectedTextRange"), rangeValue); status != 0 {
		t.Errorf("setting the selected range through AXUIElement: %d", status)
	}
	if status := perform(button, nsString("AXPress")); status != 0 {
		t.Errorf("AXPress on Save: %d", status)
	}
}

func TestGUIAccessKitMenuItemKinds(t *testing.T) {
	requireGUIAccessKit(t)
	w := openWindow(t, platform.WindowOptions{Title: "AccessKit menu item kinds", Width: 320, Height: 240, Hidden: true}, &recorder{})
	plain := &platform.AXNode{ID: "m/plain", Role: "menuitem", Label: "Plain", Checked: -1, X: 10, Y: 10, W: 120, H: 24, Actions: []string{"press"}}
	boxOff := &platform.AXNode{ID: "m/box-off", Role: "menuitemcheckbox", Label: "Wrap", Checked: 0, X: 10, Y: 36, W: 120, H: 24, Actions: []string{"press", "toggle"}}
	boxOn := &platform.AXNode{ID: "m/box-on", Role: "menuitemcheckbox", Label: "Numbers", Checked: 1, X: 10, Y: 62, W: 120, H: 24, Actions: []string{"press", "toggle"}}
	radioOff := &platform.AXNode{ID: "m/g/a", Role: "menuitemradio", Label: "All", Checked: 0, Index: new(0), X: 10, Y: 88, W: 120, H: 24, Actions: []string{"press", "toggle"}}
	radioOn := &platform.AXNode{ID: "m/g/b", Role: "menuitemradio", Label: "Active", Checked: 1, Index: new(1), X: 10, Y: 114, W: 120, H: 24, Actions: []string{"press", "toggle"}}
	group := &platform.AXNode{ID: "m/g", Role: "group", Checked: -1, Count: new(2), X: 10, Y: 88, W: 120, H: 52, Children: []*platform.AXNode{radioOff, radioOn}}
	menu := &platform.AXNode{ID: "m", Role: "menu", Checked: -1, X: 10, Y: 10, W: 120, H: 140, Children: []*platform.AXNode{plain, boxOff, boxOn, group}}
	onMain(t, func() {
		w.SetAccessibility(&platform.AXNode{ID: "root", Role: "window", Checked: -1, W: 320, H: 240, Children: []*platform.AXNode{menu}})
	})
	exerciseAccessKitFocus(t, w)
	onMain(t, func() {
		byTitle := map[string]objc.ID{}
		var walk func(objc.ID)
		walk = func(parent objc.ID) {
			for _, child := range axArray(send(parent, "accessibilityChildren")) {
				name := goString(send(child, "accessibilityTitle"))
				if name == "" {
					name = goString(send(child, "accessibilityLabel"))
				}
				if name != "" {
					byTitle[name] = child
				}
				walk(child)
			}
		}
		walk(w.view)
		for _, tc := range []struct {
			title   string
			wantVal *int64
		}{
			{"Plain", nil},
			{"Wrap", new(int64(0))},
			{"Numbers", new(int64(1))},
			{"All", new(int64(0))},
			{"Active", new(int64(1))},
		} {
			el := byTitle[tc.title]
			if el == 0 {
				t.Errorf("AccessKit element %q not found (found %v)", tc.title, byTitle)
				continue
			}
			role := goString(send(el, "accessibilityRole"))
			val := send(el, "accessibilityValue")
			if role != "AXMenuItem" {
				t.Errorf("%q role = %q, want AXMenuItem", tc.title, role)
			}
			if tc.wantVal == nil {
				if val != 0 {
					t.Errorf("%q unexpected AXValue %#x", tc.title, val)
				}
			} else if val == 0 || int64(send(val, "integerValue")) != *tc.wantVal {
				t.Errorf("%q AXValue = %#x, want %d", tc.title, val, *tc.wantVal)
			}
		}
	})
}

func TestGUIAccessKitSectionHeaders(t *testing.T) {
	requireGUIAccessKit(t)
	w := openWindow(t, platform.WindowOptions{Title: "AccessKit section headers", Width: 320, Height: 240, Hidden: true}, &recorder{})
	formSec := &platform.AXNode{ID: "form/sec", Role: "heading", Label: "Profile", Checked: -1, X: 10, Y: 10, W: 200, H: 24}
	h1 := &platform.AXNode{ID: "list/h1", Role: "heading", Label: "Group A", Checked: -1, X: 10, Y: 40, W: 200, H: 28}
	r1 := &platform.AXNode{ID: "list/r1", Role: "row", Label: "Alpha", Index: new(0), Selected: true, Checked: -1, X: 10, Y: 68, W: 200, H: 28, Actions: []string{"select"}}
	h2 := &platform.AXNode{ID: "list/h2", Role: "heading", Label: "Group B", Checked: -1, X: 10, Y: 96, W: 200, H: 28}
	r2 := &platform.AXNode{ID: "list/r2", Role: "row", Label: "Beta", Index: new(1), Checked: -1, X: 10, Y: 124, W: 200, H: 28, Actions: []string{"select"}}
	list := &platform.AXNode{
		ID: "list", Role: "list", Label: "Sections", Count: new(2), Focused: true, Checked: -1,
		X: 10, Y: 40, W: 200, H: 120, Children: []*platform.AXNode{h1, r1, h2, r2},
	}
	onMain(t, func() {
		w.SetAccessibility(&platform.AXNode{ID: "root", Role: "window", Checked: -1, W: 320, H: 240, Children: []*platform.AXNode{formSec, list}})
	})
	exerciseAccessKitFocus(t, w)
	onMain(t, func() {
		byName := map[string]objc.ID{}
		var walk func(objc.ID)
		walk = func(parent objc.ID) {
			for _, child := range axArray(send(parent, "accessibilityChildren")) {
				name := goString(send(child, "accessibilityTitle"))
				if name == "" {
					name = goString(send(child, "accessibilityLabel"))
				}
				if name == "" {
					if v := send(child, "accessibilityValue"); v != 0 {
						name = goString(v)
					}
				}
				if name != "" {
					byName[name] = child
				}
				walk(child)
			}
		}
		walk(w.view)

		for _, title := range []string{"Profile", "Group A", "Group B"} {
			el := byName[title]
			if el == 0 {
				t.Errorf("AccessKit heading %q not found (found %v)", title, byName)
				continue
			}
			// macOS NSAccessibilityHeadingRole is "AXHeading", while pinned
			// accesskit-c 0.23.2 emits "Heading" for Role::Heading (80); accepting
			// both verifies the node is not downgraded to AXGroup/AXStaticText and
			// stays forward-compatible when upgrading AccessKit.
			if role := goString(send(el, "accessibilityRole")); role != "AXHeading" && role != "Heading" {
				t.Errorf("%q role = %q, want AXHeading or Heading", title, role)
			}
			if send(el, "isAccessibilitySelected")&1 != 0 {
				t.Errorf("%q reported selected", title)
			}
		}

		alpha := byName["Alpha"]
		beta := byName["Beta"]
		listEl := byName["Sections"]
		if alpha == 0 || beta == 0 || listEl == 0 {
			t.Fatalf("missing list/rows in AccessKit tree: %v", byName)
		}
		if send(alpha, "isAccessibilitySelected")&1 == 0 {
			t.Error("Alpha row not selected")
		}
		if send(beta, "isAccessibilitySelected")&1 != 0 {
			t.Error("Beta row unexpectedly selected")
		}
		sel := axArray(send(listEl, "accessibilitySelectedChildren"))
		if len(sel) != 1 || sel[0] != alpha {
			t.Errorf("AccessKit list AXSelectedChildren = %v, want [%#x (Alpha)]", sel, alpha)
		}
	})
}

func TestGUIAccessKitInfoBarRoles(t *testing.T) {
	requireGUIAccessKit(t)
	r := &recorder{}
	w := openWindow(t, platform.WindowOptions{Title: "AccessKit InfoBar roles", Width: 480, Height: 300, Hidden: true}, r)
	infoBar := &platform.AXNode{
		ID: "info", Role: "status", Label: "Sync ready", Checked: -1, X: 10, Y: 10, W: 440, H: 44,
		Children: []*platform.AXNode{
			{ID: "info/action", Role: "button", Label: "Check", Checked: -1, X: 300, Y: 17, W: 70, H: 30, Actions: []string{"press"}},
			{ID: "info/close", Role: "button", Label: "Dismiss", Checked: -1, X: 380, Y: 18, W: 28, H: 28, Actions: []string{"press"}},
		},
	}
	msgOnlyBar := &platform.AXNode{
		ID: "msg-only", Role: "status", Label: "Connection restored", Checked: -1, X: 10, Y: 62, W: 440, H: 44,
	}
	errBar := &platform.AXNode{
		ID: "err", Role: "alert", Label: "Sync failed", Checked: -1, X: 10, Y: 114, W: 440, H: 44,
		Children: []*platform.AXNode{
			{ID: "err/action", Role: "button", Label: "Retry", Checked: -1, X: 360, Y: 121, W: 70, H: 30, Actions: []string{"press"}},
		},
	}
	onMain(t, func() {
		w.SetAccessibility(&platform.AXNode{
			ID: "root", Role: "window", Checked: -1, W: 480, H: 300,
			Children: []*platform.AXNode{infoBar, msgOnlyBar, errBar},
		})
	})
	exerciseAccessKitFocus(t, w)

	var dismissBtn objc.ID
	onMain(t, func() {
		byName := map[string]objc.ID{}
		var walk func(objc.ID)
		walk = func(parent objc.ID) {
			for _, child := range axArray(send(parent, "accessibilityChildren")) {
				name := goString(send(child, "accessibilityTitle"))
				if name == "" {
					name = goString(send(child, "accessibilityLabel"))
				}
				if name != "" {
					byName[name] = child
				}
				walk(child)
			}
		}
		walk(w.view)

		for _, tc := range []struct {
			name        string
			wantRole    string
			wantSubrole string
		}{
			{"Sync ready", "AXGroup", "AXApplicationStatus"},
			{"Connection restored", "AXGroup", "AXApplicationStatus"},
			{"Sync failed", "AXGroup", "AXApplicationAlert"},
			{"Check", "AXButton", ""},
			{"Dismiss", "AXButton", ""},
			{"Retry", "AXButton", ""},
		} {
			el := byName[tc.name]
			if el == 0 {
				t.Errorf("AccessKit element %q not found (found keys: %v)", tc.name, byName)
				continue
			}
			role := goString(send(el, "accessibilityRole"))
			subrole := goString(send(el, "accessibilitySubrole"))
			if role != tc.wantRole || subrole != tc.wantSubrole {
				t.Errorf("%q role/subrole = %q/%q, want %q/%q", tc.name, role, subrole, tc.wantRole, tc.wantSubrole)
			}
		}
		dismissBtn = byName["Dismiss"]
		if dismissBtn != 0 && !sendBool(dismissBtn, "accessibilityPerformPress") {
			t.Errorf("Dismiss button did not accept accessibilityPerformPress")
		}
	})
	if dismissBtn != 0 {
		waitFor(t, "InfoBar dismiss press action", 2*time.Second, func() (done bool) {
			onMain(t, func() {
				done = slices.Equal(r.axActions, []string{"info/close:press"})
			})
			return done
		})
	}
}

func TestGUIAccessKitDisclosure(t *testing.T) {
	requireGUIAccessKit(t)
	r := &recorder{}
	w := openWindow(t, platform.WindowOptions{Title: "AccessKit Disclosure", Width: 360, Height: 240, Hidden: true}, r)

	makeTree := func(expanded bool) *platform.AXNode {
		children := []*platform.AXNode{
			{
				ID: "details/title", Role: "button", Label: "More details",
				Expanded: new(expanded), Checked: -1,
				X: 16, Y: 16, W: 240, H: 32,
				Actions: []string{"focus", "press", "expand", "collapse"},
			},
			{
				ID: "disabled/title", Role: "button", Label: "Disabled details",
				Expanded: new(false), Disabled: true, Checked: -1,
				X: 16, Y: 90, W: 240, H: 32,
			},
		}
		if expanded {
			children = append(children[:1],
				&platform.AXNode{
					ID: "details/content/note", Role: "text",
					Label:   "Collapsible section content appears when expanded.",
					Checked: -1, X: 16, Y: 52, W: 240, H: 24,
				},
				children[1],
			)
		}
		return &platform.AXNode{
			ID: "root", Role: "window", Checked: -1, W: 360, H: 240,
			Children: children,
		}
	}

	collectByName := func() map[string]objc.ID {
		byName := map[string]objc.ID{}
		var walk func(objc.ID)
		walk = func(parent objc.ID) {
			for _, child := range axArray(send(parent, "accessibilityChildren")) {
				name := goString(send(child, "accessibilityTitle"))
				if name == "" {
					name = goString(send(child, "accessibilityLabel"))
				}
				if name == "" {
					if v := send(child, "accessibilityValue"); v != 0 {
						name = goString(v)
					}
				}
				if name != "" {
					byName[name] = child
				}
				walk(child)
			}
		}
		walk(w.view)
		return byName
	}

	var supportsExpanded bool
	checkExpandedAttr := func(phase string, el objc.ID, want bool) {
		var attrNames []string
		for _, id := range axArray(send(el, "accessibilityAttributeNames")) {
			attrNames = append(attrNames, goString(id))
		}
		attrVal := send(el, "accessibilityAttributeValue:", nsString("AXExpanded"))
		if phase == "collapsed" {
			supportsExpanded = slices.Contains(attrNames, "AXExpanded") || attrVal != 0
			if !supportsExpanded {
				t.Logf("accesskit-c 0.23.2 does not expose AXExpanded on AXButton (attrs=%v, attrVal=%#x)", attrNames, attrVal)
				return
			}
		}
		if !supportsExpanded {
			return
		}
		if got := sendBool(el, "isAccessibilityExpanded"); got != want {
			t.Errorf("%s isAccessibilityExpanded = %v, want %v", phase, got, want)
		}
		if attrVal != 0 {
			if got := sendBool(attrVal, "boolValue"); got != want {
				t.Errorf("%s AXExpanded = %v, want %v", phase, got, want)
			}
		} else {
			t.Errorf("%s AXExpanded attribute nil", phase)
		}
	}

	onMain(t, func() {
		w.SetAccessibility(makeTree(false))
	})
	exerciseAccessKitFocus(t, w)

	onMain(t, func() {
		byName := collectByName()
		titleEl := byName["More details"]
		disabledEl := byName["Disabled details"]
		if titleEl == 0 || disabledEl == 0 {
			t.Fatalf("missing AccessKit disclosure elements: %v", byName)
		}
		if got := goString(send(titleEl, "accessibilityRole")); got != "AXButton" {
			t.Errorf("More details role = %q, want AXButton", got)
		}
		if !sendBool(titleEl, "isAccessibilityEnabled") {
			t.Error("More details isAccessibilityEnabled = false, want true")
		}
		if sendBool(disabledEl, "isAccessibilityEnabled") {
			t.Error("Disabled details isAccessibilityEnabled = true, want false")
		}
		if byName["Collapsible section content appears when expanded."] != 0 {
			t.Error("collapsed content appeared in AccessKit tree")
		}
		checkExpandedAttr("collapsed", titleEl, false)
		if !sendBool(titleEl, "accessibilityPerformPress") {
			t.Error("More details did not accept accessibilityPerformPress")
		}
	})

	waitFor(t, "disclosure press action", 2*time.Second, func() (done bool) {
		onMain(t, func() {
			done = slices.Equal(r.axActions, []string{"details/title:press"})
		})
		return done
	})

	onMain(t, func() {
		w.SetAccessibility(makeTree(true))
	})
	onMain(t, func() {
		byName := collectByName()
		titleEl := byName["More details"]
		if titleEl == 0 {
			t.Fatalf("More details missing after expand: %v", byName)
		}
		if byName["Collapsible section content appears when expanded."] == 0 {
			t.Errorf("expanded content missing from AccessKit tree: %v", byName)
		}
		checkExpandedAttr("expanded", titleEl, true)

		w.SetAccessibility(makeTree(false))
	})
	onMain(t, func() {
		byName := collectByName()
		titleEl := byName["More details"]
		if titleEl == 0 {
			t.Fatalf("More details missing after recollapse: %v", byName)
		}
		if byName["Collapsible section content appears when expanded."] != 0 {
			t.Error("recollapsed content remained in AccessKit tree")
		}
		checkExpandedAttr("recollapsed", titleEl, false)
	})
}

func TestGUIAccessKitPopover(t *testing.T) {
	requireGUIAccessKit(t)
	r := &recorder{}
	w := openWindow(t, platform.WindowOptions{Title: "AccessKit Popover", Width: 360, Height: 260, Hidden: true}, r)

	makeTree := func(open, focusPop, focusTrig bool) *platform.AXNode {
		children := []*platform.AXNode{
			{
				ID: "pop-trigger", Role: "button", Label: "Quick filter",
				Focused: focusTrig, Checked: -1,
				X: 16, Y: 16, W: 140, H: 32,
				Actions: []string{"focus", "press"},
			},
		}
		if open {
			children = append(children, &platform.AXNode{
				ID: "pop", Role: "dialog", Modal: false, Label: "Filter options",
				Checked: -1, X: 16, Y: 54, W: 220, H: 96,
				Children: []*platform.AXNode{
					{
						ID: "pop/enabled", Role: "checkbox", Label: "Only active",
						Focused: focusPop, Checked: 0,
						X: 28, Y: 66, W: 180, H: 24,
						Actions: []string{"focus", "toggle"},
					},
					{
						ID: "pop/keyword", Role: "textfield", Label: "Keyword",
						Checked: -1, X: 28, Y: 96, W: 180, H: 28,
						Actions: []string{"focus", "set_value"},
					},
				},
			})
		}
		return &platform.AXNode{
			ID: "root", Role: "window", Checked: -1, W: 360, H: 260,
			Children: children,
		}
	}

	collectByName := func() map[string]objc.ID {
		byName := map[string]objc.ID{}
		var walk func(objc.ID)
		walk = func(parent objc.ID) {
			for _, child := range axArray(send(parent, "accessibilityChildren")) {
				for _, sel := range []string{"accessibilityTitle", "accessibilityLabel", "accessibilityValue"} {
					if v := send(child, sel); v != 0 {
						if name := goString(v); name != "" {
							byName[name] = child
							break
						}
					}
				}
				walk(child)
			}
		}
		walk(w.view)
		return byName
	}

	onMain(t, func() {
		w.SetAccessibility(makeTree(false, false, false))
	})
	exerciseAccessKitFocus(t, w)

	onMain(t, func() {
		byName := collectByName()
		if byName["Quick filter"] == 0 || byName["Filter options"] != 0 || byName["Only active"] != 0 {
			t.Fatalf("unexpected closed AccessKit popover elements: %v", byName)
		}
		w.SetAccessibility(makeTree(true, true, false))
	})

	onMain(t, func() {
		byName := collectByName()
		dialogEl := byName["Filter options"]
		enabledEl := byName["Only active"]
		keywordEl := byName["Keyword"]
		if dialogEl == 0 || enabledEl == 0 || keywordEl == 0 {
			t.Fatalf("missing open AccessKit popover elements: %v", byName)
		}
		role := goString(send(dialogEl, "accessibilityRole"))
		subrole := goString(send(dialogEl, "accessibilitySubrole"))
		title := goString(send(dialogEl, "accessibilityTitle"))
		label := goString(send(dialogEl, "accessibilityLabel"))
		modal := sendBool(dialogEl, "isAccessibilityModal")
		var attrs []string
		for _, id := range axArray(send(dialogEl, "accessibilityAttributeNames")) {
			attrs = append(attrs, goString(id))
		}
		t.Logf("accesskit-c 0.23.2 dialog mapping: role=%q subrole=%q title=%q label=%q modal=%v attrs=%v",
			role, subrole, title, label, modal, attrs)
		if role != "AXWindow" || subrole != "AXDialog" {
			t.Errorf("AccessKit dialog role/subrole = (%q, %q), want (AXWindow, AXDialog)", role, subrole)
		}
		if title != "Filter options" {
			t.Errorf("AccessKit dialog title = %q, want Filter options", title)
		}
		if modal {
			t.Errorf("AccessKit non-modal popover isAccessibilityModal = true, want false")
		}
		if got := goString(send(enabledEl, "accessibilityRole")); got != "AXCheckBox" {
			t.Errorf("Only active role = %q, want AXCheckBox", got)
		}
		if got := goString(send(keywordEl, "accessibilityRole")); got != "AXTextField" {
			t.Errorf("Keyword role = %q, want AXTextField", got)
		}
		if !sendBool(enabledEl, "accessibilityPerformPress") {
			t.Error("Only active did not accept accessibilityPerformPress")
		}
	})

	waitFor(t, "popover checkbox toggle action", 2*time.Second, func() (done bool) {
		onMain(t, func() {
			done = slices.Equal(r.axActions, []string{"pop/enabled:toggle"})
		})
		return done
	})

	onMain(t, func() {
		w.SetAccessibility(makeTree(false, false, true))
	})
	onMain(t, func() {
		byName := collectByName()
		if byName["Filter options"] != 0 || byName["Only active"] != 0 || byName["Keyword"] != 0 {
			t.Errorf("dismissed AccessKit popover elements remained: %v", byName)
		}
	})
}

type lazyAXHandler struct {
	recorder
	win            *window
	pubChanged     int
	treesBuilt     int
	republishOnEvt bool
	tree           *platform.AXNode
}

func (h *lazyAXHandler) AccessibilityPublicationChanged() {
	h.pubChanged++
	h.republishOnEvt = true
	if h.win != nil {
		h.win.RequestFrame()
	}
}

func (h *lazyAXHandler) Frame(info platform.FrameInfo) {
	// Capture publication gate at frame start, matching ui's build phase,
	// before onFrame runs any reentrant query.
	shouldBuild := h.win != nil && h.win.PublishesAccessibility() && h.republishOnEvt
	if shouldBuild {
		h.republishOnEvt = false
		h.treesBuilt++
		h.win.SetAccessibility(h.tree)
	}
	h.recorder.Frame(info)
}

func TestGUIAccessKitOnDemandActivation(t *testing.T) {
	requireGUIAccessKit(t)

	makeLazyWindow := func(title string, label string, focused bool) (*window, *lazyAXHandler) {
		h := &lazyAXHandler{
			tree: &platform.AXNode{
				ID: "root", Role: "window", Label: title, Checked: -1, W: 320, H: 240,
				Children: []*platform.AXNode{{
					ID: "btn", Role: "button", Label: label, Checked: -1, Focused: focused,
					X: 20, Y: 24, W: 100, H: 32, Actions: []string{"focus", "press"},
				}},
			},
		}
		var w *window
		onMain(t, func() {
			pw, err := gui.NewWindow(platform.WindowOptions{Title: title, Width: 320, Height: 240, Hidden: true}, h)
			if err != nil {
				panic(err)
			}
			w = pw.(*window)
			h.win = w
		})
		t.Cleanup(func() { onMain(t, w.Close) })
		return w, h
	}

	t.Run("ChildrenActivationAndNoUpfrontWork", func(t *testing.T) {
		w, h := makeLazyWindow("OnDemand children", "OnDemand", true)
		onMain(t, func() {
			if w.PublishesAccessibility() {
				t.Errorf("new window reported PublishesAccessibility() == true before any query")
				return
			}
			// Simulate ordinary frames before any accessibility client connects.
			w.frameRequested = true
			w.runFrame()
			w.frameRequested = true
			w.runFrame()
			if w.PublishesAccessibility() || h.pubChanged != 0 || h.treesBuilt != 0 {
				t.Errorf("ordinary frames activated or built AX tree: publishes=%v pubChanged=%d treesBuilt=%d",
					w.PublishesAccessibility(), h.pubChanged, h.treesBuilt)
			}
		})

		exerciseAccessKitFocus(t, w)
		onMain(t, func() {
			if w.PublishesAccessibility() || h.pubChanged != 0 || h.treesBuilt != 0 {
				t.Errorf("focus changes activated AX prematurely: publishes=%v pubChanged=%d treesBuilt=%d",
					w.PublishesAccessibility(), h.pubChanged, h.treesBuilt)
				return
			}
			// First query must publish immediately without waiting for another event loop turn.
			btn := axElementWithRole(w.view, "AXButton")
			if btn == 0 {
				t.Errorf("first accessibilityChildren query returned no AXButton")
				return
			}
			if got := goString(send(btn, "accessibilityTitle")); got != "OnDemand" {
				t.Errorf("button title = %q, want OnDemand", got)
			}
			if !w.PublishesAccessibility() || h.pubChanged != 1 || h.treesBuilt != 1 {
				t.Errorf("after first query: publishes=%v pubChanged=%d treesBuilt=%d, want true/1/1",
					w.PublishesAccessibility(), h.pubChanged, h.treesBuilt)
			}
			if w.timer != 0 {
				t.Errorf("synchronous activation frame left fallback timer %#x active", w.timer)
			}
			if focused := send(w.view, "accessibilityFocusedUIElement"); focused != btn {
				t.Errorf("focused element = %#x, want button %#x", focused, btn)
			}
			vp := msgConvRect(w.view, sel("convertRect:toView:"), nsRect{Origin: nsPoint{X: 30, Y: 36}, Size: nsSize{W: 1, H: 1}}, 0)
			sp := msgPointToPt(w.nsWindow, sel("convertPointToScreen:"), vp.Origin)
			if hit := send(w.view, "accessibilityHitTest:", sp); hit != btn {
				t.Errorf("hit test = %#x, want button %#x", hit, btn)
			}
			if h.pubChanged != 1 {
				t.Errorf("subsequent queries triggered AccessibilityPublicationChanged %d times, want 1", h.pubChanged)
			}
		})
	})

	t.Run("HitTestActivation", func(t *testing.T) {
		w, h := makeLazyWindow("OnDemand hit", "HitMe", false)
		onMain(t, func() {
			if w.PublishesAccessibility() {
				t.Errorf("expected inactive before HitTest")
				return
			}
			vp := msgConvRect(w.view, sel("convertRect:toView:"), nsRect{Origin: nsPoint{X: 40, Y: 36}, Size: nsSize{W: 1, H: 1}}, 0)
			sp := msgPointToPt(w.nsWindow, sel("convertPointToScreen:"), vp.Origin)
			hit := send(w.view, "accessibilityHitTest:", sp)
			if hit == 0 || goString(send(hit, "accessibilityTitle")) != "HitMe" {
				t.Errorf("first HitTest = %#x title=%q, want HitMe", hit, goString(send(hit, "accessibilityTitle")))
				return
			}
			if !w.PublishesAccessibility() || h.pubChanged != 1 || h.treesBuilt != 1 {
				t.Errorf("publishes=%v pubChanged=%d treesBuilt=%d, want true/1/1",
					w.PublishesAccessibility(), h.pubChanged, h.treesBuilt)
			}
		})
	})

	t.Run("FocusedElementActivation", func(t *testing.T) {
		w, h := makeLazyWindow("OnDemand focus", "FocusMe", true)
		exerciseAccessKitFocus(t, w)
		onMain(t, func() {
			if w.PublishesAccessibility() {
				t.Errorf("expected inactive before Focused query")
				return
			}
			focused := send(w.view, "accessibilityFocusedUIElement")
			if focused == 0 || goString(send(focused, "accessibilityTitle")) != "FocusMe" {
				t.Errorf("first accessibilityFocusedUIElement = %#x title=%q, want FocusMe",
					focused, goString(send(focused, "accessibilityTitle")))
				return
			}
			if !w.PublishesAccessibility() || h.pubChanged != 1 || h.treesBuilt != 1 {
				t.Errorf("publishes=%v pubChanged=%d treesBuilt=%d, want true/1/1",
					w.PublishesAccessibility(), h.pubChanged, h.treesBuilt)
			}
		})
	})

	t.Run("InFramePlaceholderFallback", func(t *testing.T) {
		w, h := makeLazyWindow("OnDemand in-frame", "Deferred", false)
		onMain(t, func() {
			var btnInFrame objc.ID
			h.onFrame = func() {
				if h.pubChanged == 0 {
					// First client query happens reentrantly inside Frame.
					btnInFrame = axElementWithRole(w.view, "AXButton")
				}
			}
			w.frameRequested = true
			w.runFrame()
			h.onFrame = nil
			if h.pubChanged != 1 || !w.PublishesAccessibility() {
				t.Errorf("reentrant query: pubChanged=%d publishes=%v, want 1/true", h.pubChanged, w.PublishesAccessibility())
				return
			}
			if btnInFrame != 0 || h.treesBuilt != 0 {
				t.Errorf("reentrant query should defer Frame build: btnInFrame=%#x treesBuilt=%d", btnInFrame, h.treesBuilt)
			}
		})
		waitFor(t, "deferred tree after in-frame activation", 2*time.Second, func() (done bool) {
			onMain(t, func() {
				done = axElementWithRole(w.view, "AXButton") != 0 && h.treesBuilt == 1
			})
			return done
		})
	})
}

func TestGUIAccessKitExplicitListBoxAndOption(t *testing.T) {
	requireGUIAccessKit(t)
	w := openWindow(t, platform.WindowOptions{Title: "AccessKit listbox and option", Width: 360, Height: 280, Hidden: true}, &recorder{})
	emptyBox := &platform.AXNode{ID: "empty", Role: "listbox", Label: "Empty Choices", Checked: -1, X: 10, Y: 10, W: 140, H: 24}
	trig := &platform.AXNode{
		ID: "trig", Role: "button", Label: "Choose", Focused: true, HasPopup: "listbox", Expanded: new(true),
		ActiveDescendantID: "box/o2", Checked: -1, X: 10, Y: 40, W: 140, H: 28, Actions: []string{"press", "focus"},
	}
	h1 := &platform.AXNode{ID: "box/h1", Role: "heading", Label: "Group", Checked: -1, X: 10, Y: 72, W: 200, H: 24}
	o1 := &platform.AXNode{ID: "box/o1", Role: "option", Label: "Alpha", Index: new(0), Count: new(2), Selected: true, Checked: -1, X: 10, Y: 96, W: 200, H: 28, Actions: []string{"press", "select", "deselect"}}
	o2 := &platform.AXNode{ID: "box/o2", Role: "option", Label: "Beta", Index: new(1), Count: new(2), Selected: false, Checked: -1, X: 10, Y: 124, W: 200, H: 28, Actions: []string{"press", "select", "deselect"}}
	box := &platform.AXNode{
		ID: "box", Role: "listbox", Label: "Choices", Multiselectable: true, Count: new(2), Checked: -1,
		X: 10, Y: 72, W: 200, H: 80, Children: []*platform.AXNode{h1, o1, o2},
	}

	onMain(t, func() {
		w.SetAccessibility(&platform.AXNode{ID: "root", Role: "window", Checked: -1, W: 360, H: 280, Children: []*platform.AXNode{emptyBox, trig, box}})
	})
	exerciseAccessKitFocus(t, w)
	onMain(t, func() {
		byName := map[string]objc.ID{}
		var walk func(objc.ID)
		walk = func(parent objc.ID) {
			for _, child := range axArray(send(parent, "accessibilityChildren")) {
				name := goString(send(child, "accessibilityTitle"))
				if name == "" {
					name = goString(send(child, "accessibilityLabel"))
				}
				if name == "" {
					if v := send(child, "accessibilityValue"); v != 0 {
						name = goString(v)
					}
				}
				if name != "" {
					byName[name] = child
				}
				walk(child)
			}
		}
		walk(w.view)

		emptyEl := byName["Empty Choices"]
		boxEl := byName["Choices"]
		groupEl := byName["Group"]
		alpha := byName["Alpha"]
		beta := byName["Beta"]
		trigEl := byName["Choose"]
		if emptyEl == 0 || boxEl == 0 || groupEl == 0 || alpha == 0 || beta == 0 || trigEl == 0 {
			t.Fatalf("missing AccessKit listbox nodes: %v", byName)
		}
		if got := goString(send(emptyEl, "accessibilityRole")); got != "AXList" {
			t.Errorf("empty listbox role = %q, want AXList", got)
		}
		if got := goString(send(boxEl, "accessibilityRole")); got != "AXList" {
			t.Errorf("listbox role = %q, want AXList", got)
		}
		if role := goString(send(groupEl, "accessibilityRole")); role != "AXHeading" && role != "Heading" {
			t.Errorf("section heading role = %q, want AXHeading or Heading", role)
		}
		if send(groupEl, "isAccessibilitySelected")&1 != 0 {
			t.Error("section heading reported selected")
		}
		for _, tc := range []struct {
			name string
			el   objc.ID
			sel  bool
		}{
			{"Alpha", alpha, true},
			{"Beta", beta, false},
		} {
			if got := goString(send(tc.el, "accessibilityRole")); got != "AXStaticText" {
				t.Errorf("%s role = %q, want AXStaticText", tc.name, got)
			}
			if got := send(tc.el, "isAccessibilitySelected")&1 != 0; got != tc.sel {
				t.Errorf("%s selected = %v, want %v", tc.name, got, tc.sel)
			}
		}
		if sel := axArray(send(boxEl, "accessibilitySelectedChildren")); len(sel) != 1 || sel[0] != alpha {
			t.Errorf("AccessKit listbox AXSelectedChildren = %v, want [%#x (Alpha)]", sel, alpha)
		}
		if focused := send(w.view, "accessibilityFocusedUIElement"); focused != beta {
			t.Errorf("AccessKit focused element with active descendant = %#x, want Beta %#x", focused, beta)
		}
	})

	// Multi-select update and clearing ActiveDescendantID.
	onMain(t, func() {
		o2Multi := *o2
		o2Multi.Selected = true
		boxMulti := *box
		boxMulti.Children = []*platform.AXNode{h1, o1, &o2Multi}
		trigCleared := *trig
		trigCleared.ActiveDescendantID = ""
		w.SetAccessibility(&platform.AXNode{ID: "root", Role: "window", Checked: -1, W: 360, H: 280, Children: []*platform.AXNode{emptyBox, &trigCleared, &boxMulti}})
	})
	onMain(t, func() {
		var boxEl, alpha, beta objc.ID
		var walk func(objc.ID)
		walk = func(parent objc.ID) {
			for _, child := range axArray(send(parent, "accessibilityChildren")) {
				name := goString(send(child, "accessibilityTitle"))
				if name == "" {
					name = goString(send(child, "accessibilityLabel"))
				}
				if name == "" {
					if v := send(child, "accessibilityValue"); v != 0 {
						name = goString(v)
					}
				}
				switch name {
				case "Choices":
					boxEl = child
				case "Alpha":
					alpha = child
				case "Beta":
					beta = child
				}
				walk(child)
			}
		}
		walk(w.view)
		if sel := axArray(send(boxEl, "accessibilitySelectedChildren")); len(sel) != 2 || sel[0] != alpha || sel[1] != beta {
			t.Errorf("AccessKit multiselect AXSelectedChildren = %v, want [%#x, %#x]", sel, alpha, beta)
		}
		focused := send(w.view, "accessibilityFocusedUIElement")
		if got := goString(send(focused, "accessibilityTitle")); got != "Choose" {
			t.Errorf("AccessKit focused element after clearing active descendant = %#x (%q), want Choose", focused, got)
		}
	})
}

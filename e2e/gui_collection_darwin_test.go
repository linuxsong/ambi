//go:build darwin && !ios && arm64

package e2e

import (
	"bytes"
	"os"
	"testing"
	"time"

	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"
	"github.com/linuxsong/ambi/agent"
	"github.com/linuxsong/ambi/internal/inputinject"
	"github.com/linuxsong/ambi/internal/platform/accesskit"
)

type galleryAX struct {
	app      *app
	root     uintptr
	children func(uintptr, string) []uintptr
	getAttr  func(uintptr, string) uintptr
	text     func(uintptr, string) string
	isTrue   func(uintptr, string) bool
	setTrue  func(uintptr, string) int32
	perform  func(uintptr, string) int32
	activate func(*testing.T)
}

func openGalleryAX(t *testing.T) galleryAX {
	t.Helper()
	if os.Getenv("AMBI_GUI_TESTS") != "1" {
		t.Skip("set AMBI_GUI_TESTS=1 to open real windows")
	}
	if _, err := accesskit.Load(); err != nil {
		if os.Getenv("AMBI_ACCESSKIT_LIB") != "" {
			t.Fatal(err)
		}
		t.Skip(err)
	}
	as, err := purego.Dlopen("/System/Library/Frameworks/ApplicationServices.framework/ApplicationServices", purego.RTLD_LAZY|purego.RTLD_LOCAL)
	mustAX(t, err)
	cf, err := purego.Dlopen("/System/Library/Frameworks/CoreFoundation.framework/CoreFoundation", purego.RTLD_LAZY|purego.RTLD_LOCAL)
	mustAX(t, err)
	var trusted func() bool
	var createApp func(int32) uintptr
	var copyAttr func(uintptr, uintptr, *uintptr) int32
	var setAttr func(uintptr, uintptr, uintptr) int32
	var performAction func(uintptr, uintptr) int32
	var release func(uintptr)
	var boolVal func(uintptr) bool
	var getTypeID func(uintptr) uintptr
	var boolTypeID func() uintptr
	var stringCreate func(uintptr, string, uint32) uintptr
	var stringGet func(uintptr, []byte, int, uint32) bool
	var count func(uintptr) int
	var arrayGet func(uintptr, int) uintptr
	purego.RegisterLibFunc(&trusted, as, "AXIsProcessTrusted")
	if !trusted() {
		t.Skip("the macOS accessibility client is not authorized")
	}
	purego.RegisterLibFunc(&createApp, as, "AXUIElementCreateApplication")
	purego.RegisterLibFunc(&copyAttr, as, "AXUIElementCopyAttributeValue")
	purego.RegisterLibFunc(&setAttr, as, "AXUIElementSetAttributeValue")
	purego.RegisterLibFunc(&performAction, as, "AXUIElementPerformAction")
	purego.RegisterLibFunc(&release, cf, "CFRelease")
	purego.RegisterLibFunc(&boolVal, cf, "CFBooleanGetValue")
	purego.RegisterLibFunc(&getTypeID, cf, "CFGetTypeID")
	purego.RegisterLibFunc(&boolTypeID, cf, "CFBooleanGetTypeID")
	purego.RegisterLibFunc(&stringCreate, cf, "CFStringCreateWithCString")
	purego.RegisterLibFunc(&stringGet, cf, "CFStringGetCString")
	purego.RegisterLibFunc(&count, cf, "CFArrayGetCount")
	purego.RegisterLibFunc(&arrayGet, cf, "CFArrayGetValueAtIndex")

	t.Setenv("AMBI_ACCESSKIT", "1")
	a := start(t, "examples/gallery")
	a.hello(t)
	const utf8 = 0x08000100
	root := createApp(int32(a.cmd.Process.Pid))
	t.Cleanup(func() { release(root) })
	get := func(el uintptr, name string) uintptr {
		attr := stringCreate(0, name, utf8)
		defer release(attr)
		var value uintptr
		if el == 0 || copyAttr(el, attr, &value) != 0 || value == 0 {
			return 0
		}
		t.Cleanup(func() { release(value) })
		return value
	}
	ax := galleryAX{app: a, root: root, getAttr: get}
	ax.children = func(el uintptr, name string) []uintptr {
		arr := get(el, name)
		if arr == 0 {
			return nil
		}
		nodes := make([]uintptr, count(arr))
		for i := range nodes {
			nodes[i] = arrayGet(arr, i)
		}
		return nodes
	}
	ax.text = func(el uintptr, name string) string {
		value := get(el, name)
		var buffer [256]byte
		if value == 0 || !stringGet(value, buffer[:], len(buffer), utf8) {
			return ""
		}
		text, _, _ := bytes.Cut(buffer[:], []byte{0})
		return string(text)
	}
	ax.isTrue = func(el uintptr, name string) bool {
		value := get(el, name)
		return value != 0 && getTypeID(value) == boolTypeID() && boolVal(value)
	}
	ax.setTrue = func(el uintptr, name string) int32 {
		attr := stringCreate(0, name, utf8)
		defer release(attr)
		value := objc.ID(objc.GetClass("NSNumber")).Send(objc.RegisterName("numberWithBool:"), true)
		return setAttr(el, attr, uintptr(value))
	}
	ax.perform = func(el uintptr, action string) int32 {
		act := stringCreate(0, action, utf8)
		defer release(act)
		return performAction(el, act)
	}
	ax.activate = func(t *testing.T) {
		t.Helper()
		bringFront := func() {
			_ = ax.setTrue(ax.root, "AXFrontmost")
			for _, win := range ax.children(ax.root, "AXWindows") {
				_ = ax.setTrue(win, "AXMain")
				_ = ax.perform(win, "AXRaise")
				break
			}
		}
		bringFront()
		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			if ax.isTrue(ax.root, "AXFrontmost") {
				wins := ax.children(ax.root, "AXWindows")
				if len(wins) > 0 && ax.isTrue(wins[0], "AXMain") {
					return
				}
			}
			time.Sleep(25 * time.Millisecond)
			bringFront()
		}
		t.Skip("target application could not become frontmost (display asleep, screen locked, or activation disallowed); CGEventPostToPid requires frontmost focus")
	}
	obs := a.observe(t)
	a.act(t, agent.ActParams{Rev: obs.Rev, Target: "gallery/nav/collections", Op: agent.OpActivate})
	a.observe(t)
	return ax
}

func mustAX(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func (ax galleryAX) find(el uintptr, match func(uintptr) bool) uintptr {
	if match(el) {
		return el
	}
	for _, child := range ax.children(el, "AXChildren") {
		if found := ax.find(child, match); found != 0 {
			return found
		}
	}
	return 0
}

func (ax galleryAX) row(t *testing.T, title string) uintptr {
	t.Helper()
	for _, window := range ax.children(ax.root, "AXWindows") {
		row := ax.find(window, func(el uintptr) bool {
			return ax.text(el, "AXRole") == "AXRow" && ax.find(el, func(el uintptr) bool {
				return ax.text(el, "AXTitle") == title || ax.text(el, "AXValue") == title
			}) != 0
		})
		if row != 0 {
			return row
		}
	}
	t.Fatalf("no AXRow for %q", title)
	return 0
}

func TestGUIAccessKitProjectSelection(t *testing.T) {
	ax := openGalleryAX(t)
	if status := ax.setTrue(ax.row(t, "docs"), "AXSelected"); status != 0 {
		t.Fatalf("setting AXSelected on Project docs: %d", status)
	}
	deadline := time.Now().Add(3 * time.Second)
	for {
		obs := ax.app.observe(t)
		if status := obs.Tree.Find("gallery/page/collections/status"); status == nil || status.Label == "Opened docs" {
			t.Fatalf("selecting docs changed the open status: %+v", status)
		}
		if row := obs.Tree.Find("gallery/page/collections/project/docs"); row != nil && row.Selected {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("Project docs did not become selected")
		}
		time.Sleep(25 * time.Millisecond)
	}
}

func TestGUIAccessKitFilesFocus(t *testing.T) {
	ax := openGalleryAX(t)
	obs := ax.app.observe(t)
	const file = "gallery/page/collections/files/rows/cover.png"
	ax.app.act(t, agent.ActParams{Rev: obs.Rev, Target: file, Op: agent.OpScrollTo})
	ax.app.observe(t)

	ax.activate(t)
	if status := ax.setTrue(ax.row(t, "cover.png"), "AXFocused"); status != 0 {
		t.Fatalf("setting AXFocused on Files cover.png: %d", status)
	}
	deadline := time.Now().Add(3 * time.Second)
	for {
		obs := ax.app.observe(t)
		if row := obs.Tree.Find(file); row != nil && row.Selected {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("cover.png did not receive selection from external AX focus")
		}
		time.Sleep(25 * time.Millisecond)
	}
	// A private event source posted to the process: host session modifiers
	// never turn Return into Cmd/Shift+Return.
	x := ax.app.injector(t)
	mustInject(t, x.KeyDown(inputinject.KeyReturn, 0))
	time.Sleep(15 * time.Millisecond)
	mustInject(t, x.KeyUp(inputinject.KeyReturn, 0))
	deadline = time.Now().Add(3 * time.Second)
	for {
		obs := ax.app.observe(t)
		status := obs.Tree.Find("gallery/page/collections/status")
		if status != nil && status.Label == "Opened cover.png" {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("Return did not open cover.png: %+v", status)
		}
		time.Sleep(25 * time.Millisecond)
	}
}

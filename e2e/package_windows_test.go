//go:build windows

package e2e

import (
	"archive/zip"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// TestWindowsPackagedApp runs the actual zip outside the repository. The
// VM receives it from the host; on a Windows development machine the test
// builds the same fixture locally. The fixture itself checks GetConsoleWindow.
func TestWindowsPackagedApp(t *testing.T) {
	if os.Getenv("AMBI_GUI_TESTS") != "1" {
		t.Skip("set AMBI_GUI_TESTS=1 to open real windows")
	}
	packages := os.Getenv("AMBI_E2E_BIN")
	if packages == "" {
		packages = t.TempDir()
		cmd := exec.Command("go", "run", "../cmd/ambi-bundle", "-target", "windows/amd64",
			"-exe", "packaged", "-name", "Packaged fixture", "-version", "1.2.3",
			"-icon", "testdata/packaged/icon.png", "-o", packages, "./testdata/packaged")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("ambi-bundle: %v\n%s", err, out)
		}
	}
	root := t.TempDir()
	z, err := zip.OpenReader(filepath.Join(packages, "packaged-1.2.3-windows-amd64.zip"))
	if err != nil {
		t.Fatal(err)
	}
	defer z.Close()
	if err := os.CopyFS(root, &z.Reader); err != nil {
		t.Fatal(err)
	}
	exe := filepath.Join(root, "packaged", "packaged.exe")
	checkPackagedVersion(t, exe)
	for _, name := range []string{"accesskit.dll", "accesskit.dll.VERSION"} {
		if fi, err := os.Stat(filepath.Join(root, "packaged", name)); err != nil || fi.Size() == 0 {
			t.Fatalf("packaged zip missing non-empty %s: %v", name, err)
		}
	}

	t.Setenv("AMBI_WGPU_LIB", "")
	t.Setenv("AMBI_ACCESSKIT_LIB", "")
	t.Setenv("AMBI_AGENT", "stdio")
	cmd := exec.Command(exe)
	cmd.Dir = t.TempDir()
	a := launch(t, cmd)
	a.hello(t)
	if a.observe(t).Tree.Find("greeting") == nil {
		t.Fatal("packaged app did not present its view")
	}
	a.shot(t, "windows-packaged")

	user32 := windows.NewLazySystemDLL("user32.dll")
	title := windows.StringToUTF16Ptr(fmt.Sprintf("Ambi packaged fixture %d", cmd.Process.Pid))
	hwnd, _, _ := user32.NewProc("FindWindowW").Call(uintptr(unsafe.Pointer(windows.StringToUTF16Ptr("AmbiWindow"))), uintptr(unsafe.Pointer(title)))
	if hwnd == 0 {
		t.Fatal("could not find the packaged application's window")
	}
	const wmGetIcon = 0x007f
	send := user32.NewProc("SendMessageW")
	for _, kind := range []uintptr{0, 1} { // ICON_SMALL and ICON_BIG
		if icon, _, _ := send.Call(hwnd, wmGetIcon, kind, 0); icon == 0 {
			t.Errorf("WM_GETICON(%d) returned no icon", kind)
		}
	}
	dpi, _, _ := user32.NewProc("GetWindowDpiAwarenessContext").Call(hwnd)
	const perMonitorV2 = ^uintptr(3) // DPI_AWARENESS_CONTEXT_PER_MONITOR_AWARE_V2
	equal, _, _ := user32.NewProc("AreDpiAwarenessContextsEqual").Call(dpi, perMonitorV2)
	if equal == 0 {
		t.Errorf("window DPI context %#x is not per-monitor V2", dpi)
	}

	// Verify the bundled accesskit.dll serves UIA3 out of the box with no AMBI_ACCESSKIT_LIB.
	client := newUIAE2EClient(t)
	defer client.close()
	uiaRoot, err := client.elementFromHandle(hwnd)
	if err != nil {
		t.Fatalf("packaged app ElementFromHandle: %v", err)
	}
	defer uiaRoot.release()
	deadline := time.Now().Add(5 * time.Second)
	var lastTree string
	for {
		nodes, free := client.walk(uiaRoot)
		var sawGreeting bool
		for _, n := range nodes {
			if n.name == "Packaged window" {
				sawGreeting = true
				break
			}
		}
		if sawGreeting {
			free()
			break
		}
		lastTree = formatE2EUIATree(nodes)
		free()
		if time.Now().After(deadline) {
			dumpE2EUIAArtifact("packaged-uia-tree.log", lastTree)
			t.Fatalf("packaged app UIA3 tree missing %q:\n%s", "Packaged window", lastTree)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func checkPackagedVersion(t *testing.T, exe string) {
	t.Helper()
	var handle windows.Handle
	size, err := windows.GetFileVersionInfoSize(exe, &handle)
	if err != nil || size == 0 {
		t.Fatalf("GetFileVersionInfoSize: %d, %v", size, err)
	}
	data := make([]byte, size)
	block := unsafe.Pointer(&data[0])
	if err := windows.GetFileVersionInfo(exe, 0, size, block); err != nil {
		t.Fatal(err)
	}
	var fixed *windows.VS_FIXEDFILEINFO
	var length uint32
	if err := windows.VerQueryValue(block, `\`, unsafe.Pointer(&fixed), &length); err != nil {
		t.Fatal(err)
	}
	if fixed == nil || length < uint32(unsafe.Sizeof(*fixed)) {
		t.Fatal("missing VS_FIXEDFILEINFO")
	}
	if fixed.FileVersionMS != 1<<16|2 || fixed.FileVersionLS != 3<<16 {
		t.Errorf("file version %#x:%#x, want 1.2.3.0", fixed.FileVersionMS, fixed.FileVersionLS)
	}
}

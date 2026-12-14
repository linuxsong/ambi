//go:build windows

package win32

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
	"unsafe"

	"github.com/linuxsong/ambi/internal/platform"
)

// Functions only the file dialog and tray tests use.
var (
	procFindWindowExW            = user32.NewProc("FindWindowExW")
	procGetMenuItemCount         = user32.NewProc("GetMenuItemCount")
	procGetMenuState             = user32.NewProc("GetMenuState")
	procGetMenuStringW           = user32.NewProc("GetMenuStringW")
	procGetSubMenu               = user32.NewProc("GetSubMenu")
	procGetWindow                = user32.NewProc("GetWindow")
	procGetWindowThreadProcessId = user32.NewProc("GetWindowThreadProcessId")
	procIsWindowEnabled          = user32.NewProc("IsWindowEnabled")
)

const (
	gwOwner      = 4
	mnGetHMenu   = 0x01e1
	mfByPosition = 0x400
	classDialog  = "#32770"
	classMenu    = "#32768"
)

// threadWindow returns a visible window of the class on the UI thread
// that owner owns (any owner when owner is 0), or 0.
func (h *harness) threadWindow(class string, owner uintptr) uintptr {
	name := utf16Ptr(class)
	for hwnd := uintptr(0); ; {
		hwnd = call(procFindWindowExW, 0, hwnd, uintptr(unsafe.Pointer(name)), 0)
		if hwnd == 0 {
			return 0
		}
		if uint32(call(procGetWindowThreadProcessId, hwnd, 0)) != h.p.thread.Load() || call(procIsWindowVisible, hwnd) == 0 {
			continue
		}
		if owner == 0 || call(procGetWindow, hwnd, gwOwner) == owner {
			return hwnd
		}
	}
}

// findWindow waits up to d for threadWindow(class, owner) and returns it,
// or 0.
func (h *harness) findWindow(class string, owner uintptr, d time.Duration) uintptr {
	deadline := time.Now().Add(d)
	for {
		if hwnd := h.threadWindow(class, owner); hwnd != 0 {
			return hwnd
		}
		if time.Now().After(deadline) {
			return 0
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func (h *harness) waitWindow(what, class string, owner uintptr) uintptr {
	h.t.Helper()
	hwnd := h.findWindow(class, owner, 20*time.Second)
	if hwnd == 0 {
		h.fatalf("no %s; %s", what, h.threadState())
	}
	return hwnd
}

type dialogResult struct {
	paths []string
	err   error
}

func (h *harness) openFiles(opts platform.OpenOptions) chan dialogResult {
	c := make(chan dialogResult, 1)
	h.do(func() {
		h.p.OpenFiles(nil, opts, func(paths []string, err error) { c <- dialogResult{paths, err} })
	})
	return c
}

func (h *harness) saveFile(opts platform.SaveOptions) chan dialogResult {
	c := make(chan dialogResult, 1)
	h.do(func() {
		h.p.SaveFile(nil, opts, func(path string, err error) {
			var paths []string
			if path != "" {
				paths = []string{path}
			}
			c <- dialogResult{paths, err}
		})
	})
	return c
}

func (h *harness) result(c chan dialogResult) dialogResult {
	h.t.Helper()
	select {
	case r := <-c:
		return r
	case <-time.After(20 * time.Second):
		h.fatalf("no file dialog result; %s", h.threadState())
		return dialogResult{}
	}
}

// dialogDo runs fn on the UI thread with the file dialog that is shown.
func (h *harness) dialogDo(fn func(d comObject)) {
	h.t.Helper()
	h.do(func() {
		if h.p.dialog == 0 {
			h.t.Errorf("no file dialog is shown")
			return
		}
		fn(h.p.dialog)
	})
}

// showsFolder reports whether the dialog shows the folder dir within d.
func (h *harness) showsFolder(dir string, d time.Duration) (bool, string) {
	h.t.Helper()
	var folder string
	return h.poll(d, func() bool {
		var item comObject
		if h.p.dialog == 0 || failed(h.p.dialog.call(fileDialogGetFolder, uintptr(unsafe.Pointer(&item)))) {
			return false
		}
		defer item.release()
		folder, _ = item.path()
		return sameFile(folder, dir)
	}), folder
}

func (h *harness) waitFolder(dir string) {
	h.t.Helper()
	if ok, folder := h.showsFolder(dir, 10*time.Second); !ok {
		h.fatalf("dialog folder %q, want %q", folder, dir)
	}
}

// navigate makes the dialog show the folder dir. Wine applies SetFolder
// only before Show; then the folder is typed, as a user would.
func (h *harness) navigate(dir string) {
	h.t.Helper()
	h.dialogDo(func(d comObject) {
		var item comObject
		hr := uint32(call(procSHCreateItemFromParsingName, uintptr(unsafe.Pointer(utf16Ptr(dir))), 0,
			uintptr(unsafe.Pointer(&iidShellItem)), uintptr(unsafe.Pointer(&item))))
		if failed(hr) {
			h.t.Errorf("SHCreateItemFromParsingName: %#x", hr)
			return
		}
		d.call(fileDialogSetFolder, uintptr(item))
		item.release()
	})
	if ok, _ := h.showsFolder(dir, 2*time.Second); ok {
		return
	}
	h.t.Logf("SetFolder did not navigate; typing the folder")
	h.setFileName(dir)
	h.press(vkReturn)
	h.waitFolder(dir)
	h.setFileName("")
}

func (h *harness) setFileName(name string) {
	h.dialogDo(func(d comObject) { d.call(fileDialogSetFileName, uintptr(unsafe.Pointer(utf16Ptr(name)))) })
}

func sameFile(a, b string) bool {
	fa, err := os.Stat(a)
	if err != nil {
		return false
	}
	fb, err := os.Stat(b)
	return err == nil && os.SameFile(fa, fb)
}

// checkPaths compares the result with want in any order.
func checkPaths(t *testing.T, what string, r dialogResult, want ...string) {
	t.Helper()
	got := slices.Clone(r.paths)
	base := func(a, b string) int { return strings.Compare(filepath.Base(a), filepath.Base(b)) }
	slices.SortFunc(got, base)
	want = slices.Clone(want)
	slices.SortFunc(want, base)
	ok := r.err == nil && len(got) == len(want)
	for i := 0; ok && i < len(got); i++ {
		ok = sameFile(got[i], want[i])
	}
	if !ok {
		t.Errorf("%s: %q, %v; want %q", what, r.paths, r.err, want)
	}
}

func TestWin32FileDialogs(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"a.txt", "b.log", "c.txt"} {
		if err := os.WriteFile(filepath.Join(dir, name), nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	var quitting chan dialogResult
	runHarness(t, func(h *harness) {
		p := h.p
		h.useLayout(layoutUS)
		w := h.open(platform.WindowOptions{Title: "dialogs", Width: 320, Height: 200}, &recorder{})
		h.place(w, 100, 100)
		h.activate(w)

		// The dialog is modal to the active window and has the title; a
		// second one waits for nothing and fails.
		note("== open")
		c := h.openFiles(platform.OpenOptions{Title: "Pick a text", AllowedSuffixes: []string{".txt"}})
		dialog := h.waitWindow("open dialog", classDialog, w.hwnd)
		if got := windowText(dialog); got != "Pick a text" {
			t.Errorf("dialog title %q", got)
		}
		if call(procIsWindowEnabled, w.hwnd) != 0 {
			t.Errorf("owner enabled while the dialog is shown")
		}
		if r := h.result(h.openFiles(platform.OpenOptions{})); !errors.Is(r.err, errDialogShown) {
			t.Errorf("second dialog: %q, %v", r.paths, r.err)
		}
		h.navigate(dir)
		h.setFileName("a.txt")
		h.press(vkReturn)
		checkPaths(t, "open", h.result(c), filepath.Join(dir, "a.txt"))
		if call(procIsWindowEnabled, w.hwnd) == 0 {
			t.Errorf("owner disabled after the dialog")
		}

		note("== cancel")
		c = h.openFiles(platform.OpenOptions{})
		h.waitWindow("open dialog", classDialog, w.hwnd)
		h.press(vkEscape)
		if r := h.result(c); r.paths != nil || r.err != nil {
			t.Errorf("cancelled: %q, %v", r.paths, r.err)
		}

		note("== multiple")
		c = h.openFiles(platform.OpenOptions{Multiple: true, AllowedSuffixes: []string{".txt", "log"}})
		h.waitWindow("open dialog", classDialog, w.hwnd)
		h.navigate(dir)
		h.setFileName(`"a.txt" "b.log"`)
		h.press(vkReturn)
		checkPaths(t, "multiple", h.result(c), filepath.Join(dir, "a.txt"), filepath.Join(dir, "b.log"))

		// Entering a folder chooses it, or opens it: then the current
		// folder is chosen when no name is given.
		note("== directories")
		c = h.openFiles(platform.OpenOptions{Directories: true, AllowedSuffixes: []string{".txt"}})
		h.waitWindow("folder dialog", classDialog, w.hwnd)
		h.dialogDo(func(d comObject) {
			var options uint32
			d.call(fileDialogGetOptions, uintptr(unsafe.Pointer(&options)))
			if options&fosPickFolders == 0 {
				t.Errorf("options %#x without FOS_PICKFOLDERS", options)
			}
		})
		h.setFileName(dir)
		h.press(vkReturn)
		var r dialogResult
		select {
		case r = <-c:
		case <-time.After(3 * time.Second):
			t.Logf("folder dialog still shown after entering the folder; choosing the current one")
			h.waitFolder(dir)
			h.setFileName("")
			h.press(vkReturn)
			r = h.result(c)
		}
		checkPaths(t, "directories", r, dir)

		// The save dialog starts in the directory with the name, appends
		// the suffix and creates no file.
		note("== save")
		c = h.saveFile(platform.SaveOptions{Title: "Export", Directory: dir, Name: "out", AllowedSuffixes: []string{".csv"}})
		dialog = h.waitWindow("save dialog", classDialog, w.hwnd)
		if got := windowText(dialog); got != "Export" {
			t.Errorf("save dialog title %q", got)
		}
		h.waitFolder(dir)
		// Windows 11 shows the name with the suffix of the selected
		// type; Wine shows it as given.
		h.dialogDo(func(d comObject) {
			var name uintptr
			d.call(fileDialogGetFileName, uintptr(unsafe.Pointer(&name)))
			if got := taskString(name); got != "out" && got != "out.csv" {
				t.Errorf("save dialog name %q", got)
			}
		})
		h.press(vkReturn)
		r = h.result(c)
		if len(r.paths) != 1 || r.err != nil || filepath.Base(r.paths[0]) != "out.csv" || !sameFile(filepath.Dir(r.paths[0]), dir) {
			t.Errorf("save: %q, %v", r.paths, r.err)
		} else if _, err := os.Stat(r.paths[0]); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("save created the file: %v", err)
		}

		// Replacing a file asks first.
		note("== replace")
		c = h.saveFile(platform.SaveOptions{Directory: dir, Name: "a.txt"})
		dialog = h.waitWindow("save dialog", classDialog, w.hwnd)
		h.waitFolder(dir)
		h.press(vkReturn)
		h.waitWindow("replace confirmation", classDialog, dialog)
		h.press('Y')
		checkPaths(t, "replace", h.result(c), filepath.Join(dir, "a.txt"))

		// Quit closes the dialog, which reports a cancel.
		note("== quit")
		quitting = h.openFiles(platform.OpenOptions{})
		h.waitWindow("open dialog", classDialog, w.hwnd)
		p.Quit()
	})
	select {
	case r := <-quitting:
		if r.paths != nil || r.err != nil {
			t.Errorf("quit: %q, %v", r.paths, r.err)
		}
	default:
		if quitting != nil {
			t.Errorf("quit: no result")
		}
	}
}

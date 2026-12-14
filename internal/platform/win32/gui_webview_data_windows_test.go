//go:build windows

package win32

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/linuxsong/ambi/internal/platform"
	"golang.org/x/sys/windows"
)

const (
	testWebProfileName = 3 // ICoreWebView2Profile
	testWebProfilePath = 5
)

func testWebProfile(core comObject) (string, string) {
	v13 := core.query(&iidWebCore13)
	if v13 == 0 {
		return "", ""
	}
	defer v13.release()
	profile, hr := v13.interfaceAt(webGetProfile)
	if failed(hr) || profile == 0 {
		return "", ""
	}
	defer profile.release()
	name, _ := webString(profile, testWebProfileName)
	path, _ := webString(profile, testWebProfilePath)
	return name, path
}

func TestGUIWebViewWebsiteData(t *testing.T) {
	requireWebView2(t)
	const sentinel = "ambi_ephemeral_website_data"
	server := webPage("<title>Website data</title>")
	defer server.Close()
	profilePaths := make([]string, 0, 2)
	var browser windows.Handle
	runHarness(t, func(h *harness) {
		rec := &webViewRecorder{}
		w := webViewTestWindow(h, rec)
		persistent, privateOne, privateTwo := webViewTestSpec("default"), webViewTestSpec("private-one"), webViewTestSpec("private-two")
		privateOne.Config = platform.WebViewConfig{Ephemeral: true}
		privateTwo.Config = privateOne.Config
		specs := []platform.HostSpec{persistent, privateOne, privateTwo}
		h.do(func() { w.SyncHosts(specs) })
		for _, spec := range specs {
			webLoad(h, w, rec, spec.ID, server.URL+"/")
		}
		h.do(func() {
			first, pathOne := testWebProfile(w.webHosts[privateOne.ID].core)
			second, pathTwo := testWebProfile(w.webHosts[privateTwo.ID].core)
			if first == "" || second == "" || first == second || pathOne == "" || pathTwo == "" || pathOne == pathTwo {
				t.Errorf("private profile identities: %q %q, %q %q", first, pathOne, second, pathTwo)
			}
			profilePaths = append(profilePaths, pathOne, pathTwo)
		})
		const set = `localStorage.setItem("ambi_ephemeral_website_data", "saved");
			document.cookie = "ambi_ephemeral_website_data=saved; Max-Age=3600"; true`
		const read = `[localStorage.getItem("ambi_ephemeral_website_data"), document.cookie]`
		const saved = `["saved","ambi_ephemeral_website_data=saved"]`
		const empty = `[null,""]`
		check := func(id, js string, req uint64, want string) {
			if ev := webEvalEvent(h, w, rec, id, js, req); ev.Err != nil || ev.Result != want {
				t.Errorf("%s Eval %d: %+v, want %s", id, req, ev, want)
			}
		}
		check(privateOne.ID, set, 1, "true")
		check(privateOne.ID, read, 2, saved)
		check(privateTwo.ID, read, 3, empty)
		check(persistent.ID, read, 4, empty)
		check(persistent.ID, set, 5, "true")
		h.do(func() { w.SyncHosts([]platform.HostSpec{privateOne, privateTwo}) })
		var done bool
		h.do(func() {
			h.p.ClearWebsiteData(func(err error) {
				done = true
				if err != nil {
					t.Errorf("clear default store with no default host mounted: %v", err)
				}
			})
		})
		h.waitFor("ClearWebsiteData", func() bool { return done })
		h.do(func() { w.SyncHosts(specs) })
		webLoad(h, w, rec, persistent.ID, server.URL+"/")
		check(persistent.ID, read, 6, empty)
		check(privateOne.ID, read, 7, saved)

		// Repeat the clear with no WebView mounted anywhere.
		h.do(func() {
			done = false
			browser = watchWebTestBrowser(t, w.webHosts[privateOne.ID].core)
			w.SyncHosts(nil)
			h.p.ClearWebsiteData(func(err error) {
				done = true
				if err != nil {
					t.Errorf("clear with no WebViews: %v", err)
				}
			})
		})
		h.waitFor("ClearWebsiteData without mounted WebViews", func() bool { return done })
	})
	waitWebTestBrowser(t, browser)
	for _, path := range profilePaths {
		if path == "" {
			continue
		}
		err := filepath.WalkDir(path, func(name string, file fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if file.IsDir() {
				return nil
			}
			// Website data files may be absent or have empty backing stores.
			// Look for the test key in Local Storage and the cookie database.
			if !strings.Contains(name, "Local Storage") && !strings.HasPrefix(file.Name(), "Cookies") {
				return nil
			}
			data, err := os.ReadFile(name)
			if err == nil && bytes.Contains(data, []byte(sentinel)) {
				t.Errorf("InPrivate persisted the test website data in %s", name)
			}
			return err
		})
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("inspect InPrivate profile %s: %v", path, err)
		}
	}
}

func TestGUIWebViewWebsiteDataAcrossProcesses(t *testing.T) {
	requireWebView2(t)
	const (
		child     = "AMBI_TEST_WEBVIEW_PERSIST_MODE"
		address   = "AMBI_TEST_WEBVIEW_PERSIST_URL"
		directory = "AMBI_TEST_WEBVIEW_PERSIST_DIR"
		set       = `localStorage.setItem("ambi-test", "disk"); document.cookie = "ambi-test=disk; Max-Age=3600"; true`
		read      = `[localStorage.getItem("ambi-test"), document.cookie]`
	)
	if mode := os.Getenv(child); mode != "" {
		t.Setenv("LOCALAPPDATA", os.Getenv(directory))
		var browser windows.Handle
		runHarness(t, func(h *harness) {
			rec := &webViewRecorder{}
			w := webViewTestWindow(h, rec)
			spec := webViewTestSpec("web")
			h.do(func() { w.SyncHosts([]platform.HostSpec{spec}) })
			webLoad(h, w, rec, spec.ID, os.Getenv(address))
			if mode == "write" {
				if ev := webEvalEvent(h, w, rec, spec.ID, set, 1); ev.Err != nil || ev.Result != "true" {
					t.Errorf("write website data: %+v", ev)
				}
			}
			if ev := webEvalEvent(h, w, rec, spec.ID, read, 2); ev.Err != nil || ev.Result != `["disk","ambi-test=disk"]` {
				t.Errorf("%s process read website data: %+v", mode, ev)
			}
			h.do(func() {
				browser = watchWebTestBrowser(t, w.webHosts[spec.ID].core)
				w.Close()
			})
		})
		waitWebTestBrowser(t, browser)
		return
	}

	server := webPage("<title>Persistent store</title>")
	defer server.Close()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	store := t.TempDir()
	for _, mode := range []string{"write", "read"} {
		ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
		cmd := exec.CommandContext(ctx, exe, "-test.run=^TestGUIWebViewWebsiteDataAcrossProcesses$", "-test.v")
		cmd.Env = append(os.Environ(), child+"="+mode, address+"="+server.URL+"/", directory+"="+store)
		output, err := cmd.CombinedOutput()
		cancel()
		if err != nil {
			t.Fatalf("%s subprocess: %v\n%s", mode, err, output)
		}
		t.Logf("%s subprocess: %s", mode, output)
	}
}

func watchWebTestBrowser(t *testing.T, core comObject) windows.Handle {
	t.Helper()
	pid, _ := webUint(core, testWebBrowserPID)
	browser, err := windows.OpenProcess(windows.SYNCHRONIZE, false, pid)
	if err != nil {
		t.Errorf("watch WebView2 browser shutdown: %v", err)
	}
	return browser
}

func waitWebTestBrowser(t *testing.T, browser windows.Handle) {
	t.Helper()
	if browser != 0 {
		defer windows.CloseHandle(browser)
		if result, err := windows.WaitForSingleObject(browser, 15_000); err != nil || result != windows.WAIT_OBJECT_0 {
			t.Errorf("WebView2 browser did not exit: result %d, %v", result, err)
		}
	}
}

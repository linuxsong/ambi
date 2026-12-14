//go:build darwin && !ios && arm64

package darwin

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"image/color"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/linuxsong/ambi/internal/platform"
)

func TestGUIWebViewGeometryAndSnapshot(t *testing.T) {
	requireGUI(t)
	var w *window
	s := platform.HostSpec{
		ID: "web", Kind: platform.HostWebView, Mode: platform.HostLive,
		Rect:   platform.Rect{X: 10, Y: 20, W: 180, H: 120},
		Clip:   platform.Rect{X: 10, Y: 50, W: 150, H: 90},
		Config: platform.WebViewConfig{Ephemeral: true},
	}
	onMain(t, func() {
		var err error
		w, err = newWindow(gui, platform.WindowOptions{Title: "WebView test", Width: 300, Height: 200, Hidden: true}, &webTestHandler{allow: func(s string) bool { return s == "about:blank" }})
		if err != nil {
			panic(err)
		}
		w.SyncHosts([]platform.HostSpec{s})
		h := w.webHosts[s.ID]
		if h == nil || sendBool(h.container, "isHidden") {
			panic("live host is missing or hidden")
		}
		if got := msgRect(h.view, sel("frame")); got.Origin.Y != -30 || got.Size.W != 180 {
			panic("web view frame does not account for its clip")
		}
		send(h.view, "loadHTMLString:baseURL:", nsString("<body style='background:linear-gradient(#20a040 60px,#a02040 60px);margin:0;height:120px'>"), uintptr(0))
	})
	t.Cleanup(func() { onMain(t, w.Close) })

	waitFor(t, "web page navigation", 5*time.Second, func() bool {
		var loaded bool
		onMain(t, func() {
			view := w.webHosts[s.ID].view
			loaded = send(view, "URL") != 0 && !sendBool(view, "isLoading")
		})
		return loaded
	})

	s.Mode = platform.HostSnapshot
	s.Occlude = platform.Rect{X: 30, Y: 60, W: 40, H: 30}
	onMain(t, func() { w.SyncHosts([]platform.HostSpec{s}) })
	var snap platform.HostImage
	waitFor(t, "local snapshot", 5*time.Second, func() bool {
		onMain(t, func() { snap = w.HostSnapshot(s.ID) })
		return snap.Pixels != nil
	})
	if snap.Region != (platform.Rect{X: 20, Y: 40, W: 40, H: 30}) {
		t.Fatalf("snapshot region: %+v", snap.Region)
	}
	center := snap.Pixels.Bounds().Max.Div(2)
	r, g, b, a := color.NRGBAModel.Convert(snap.Pixels.At(center.X, center.Y)).RGBA()
	if g <= r || g <= b || a != 0xffff {
		t.Fatalf("snapshot pixel at %v = %04x/%04x/%04x/%04x; want green", center, r, g, b, a)
	}
	onMain(t, func() {
		h := w.webHosts[s.ID]
		first := w.BeginHostFrame([]platform.HostSpec{s})
		if h.mask != 0 {
			panic("mask applied before snapshot presentation")
		}
		first(true)
		second := w.BeginHostFrame([]platform.HostSpec{s})
		if h.mask == 0 || sendBool(h.container, "isHidden") {
			panic("partial coverage should mask only the occluded region")
		}
		second(true)
		s.Mode, s.Occlude = platform.HostLive, platform.Rect{}
		w.BeginHostFrame([]platform.HostSpec{s})(true)
		w.SyncHosts([]platform.HostSpec{s})
		if h.mask != 0 || h.snapshot.Pixels != nil {
			panic("return to live did not clear the mask and snapshot")
		}
		s.Mode, s.Clip = platform.HostHidden, platform.Rect{}
		w.SyncHosts([]platform.HostSpec{s})
		if w.webHosts[s.ID] != h || !sendBool(h.container, "isHidden") {
			panic("hidden host was replaced or still visible")
		}
		w.SyncHosts(nil)
		if len(w.webHosts) != 0 || h.view != 0 {
			panic("absent host still owns a WKWebView")
		}
	})
}

const readWebsiteData = `[localStorage.getItem("ambi_adr013"), document.cookie]`

const websiteDataBundlePrefix = "dev.ambi.test.website-data."

// Re-exec under a fresh bundle ID so clearing the default store cannot
// affect another application (including another run of these tests).
func inWebsiteDataTestBundle(t *testing.T) bool {
	t.Helper()
	if os.Getenv("AMBI_WEBSITE_DATA_TEST_BUNDLE") != "" {
		requireWebsiteDataTestBundle(t)
		return true
	}
	id := websiteDataBundlePrefix + strings.ToLower(rand.Text())
	contents := filepath.Join(t.TempDir(), "WebsiteData.app", "Contents")
	const exe = "website-data.test"
	bin := filepath.Join(contents, "MacOS", exe)
	if err := os.MkdirAll(filepath.Dir(bin), 0700); err != nil {
		t.Fatal(err)
	}
	plist := fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<plist version="1.0"><dict>
<key>CFBundleIdentifier</key><string>%s</string>
<key>CFBundleExecutable</key><string>%s</string>
<key>CFBundlePackageType</key><string>APPL</string>
</dict></plist>`, id, exe)
	if err := os.WriteFile(filepath.Join(contents, "Info.plist"), []byte(plist), 0600); err != nil {
		t.Fatal(err)
	}
	source, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(source)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(bin, data, 0700); err != nil {
		t.Fatal(err)
	}
	// Clean up in the parent, after CombinedOutput has waited for the child
	// and the child has finished using its store.
	t.Cleanup(func() { cleanupWebsiteDataTestBundle(t, id) })
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, "-test.run=^"+t.Name()+"$", "-test.v")
	cmd.Env = append(os.Environ(), "AMBI_WEBSITE_DATA_TEST_BUNDLE="+id)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("isolated test bundle %s: %v\n%s", id, err, out)
	}
	t.Logf("isolated test bundle %s:\n%s", id, out)
	return false
}

func cleanupWebsiteDataTestBundle(t *testing.T, id string) {
	t.Helper()
	if random, ok := strings.CutPrefix(id, websiteDataBundlePrefix); !ok || random == "" || filepath.Base(id) != id {
		t.Errorf("refusing website data cleanup for invalid test bundle ID %q", id)
		return
	}
	home, err := os.UserHomeDir()
	if err != nil {
		t.Errorf("find home for website data cleanup: %v", err)
		return
	}
	for _, path := range []string{
		filepath.Join(home, "Library", "WebKit", id),
		filepath.Join(home, "Library", "Caches", id),
		filepath.Join(home, "Library", "HTTPStorages", id+".binarycookies"),
	} {
		if base := filepath.Base(path); base != id && base != id+".binarycookies" {
			t.Errorf("refusing website data cleanup for unexpected path %q", path)
			continue
		}
		if err := os.RemoveAll(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("remove test website data %q: %v", path, err)
		}
	}
}

func requireWebsiteDataTestBundle(t *testing.T) {
	t.Helper()
	want := os.Getenv("AMBI_WEBSITE_DATA_TEST_BUNDLE")
	var got string
	onMain(t, func() { got = goString(send(send(class("NSBundle"), "mainBundle"), "bundleIdentifier")) })
	if !strings.HasPrefix(want, websiteDataBundlePrefix) || got != want {
		t.Fatalf("website data test needs an isolated bundle ID; got %q, expected %q", got, want)
	}
}

func websiteDataServer(t *testing.T) string {
	t.Helper()
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprint(w, `<!doctype html><title>Website data test</title><script>
function writeData(value) {
	localStorage.setItem("ambi_adr013", value);
	document.cookie = "ambi_adr013=" + value + "; Max-Age=3600; Path=/";
}
</script>`)
	}))
	t.Cleanup(s.Close)
	return s.URL + "/"
}

func clearWebsiteDataForTest(t *testing.T) {
	t.Helper()
	requireWebsiteDataTestBundle(t)
	done := make(chan error, 1)
	onMain(t, func() { gui.ClearWebsiteData(func(err error) { done <- err }) })
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("timed out clearing website data")
	}
}

func withWebsiteDataView(t *testing.T, address string, config any, check func(eval func(string) string)) {
	t.Helper()
	rec := &webTestHandler{allow: func(url string) bool { return url == address }}
	var w *window
	onMain(t, func() {
		var err error
		w, err = newWindow(gui, platform.WindowOptions{Title: "Website data test", Width: 300, Height: 200, Hidden: true}, rec)
		if err != nil {
			panic(err)
		}
	})
	defer onMain(t, w.Close)
	command := func(cmd platform.WebViewCommand) {
		if err := w.HostCommand("web", cmd); err != nil {
			panic(err)
		}
	}
	onMain(t, func() {
		r := platform.Rect{W: 300, H: 200}
		w.SyncHosts([]platform.HostSpec{{
			ID: "web", Kind: platform.HostWebView, Rect: r, Clip: r, Mode: platform.HostLive, Config: config,
		}})
		command(platform.WebViewCommand{Kind: platform.WebViewCmdNavigate, URL: address})
	})
	await := func(what string, match func(platform.WebViewEvent) bool) platform.WebViewEvent {
		t.Helper()
		var result platform.WebViewEvent
		waitFor(t, what, 10*time.Second, func() bool {
			found := false
			onMain(t, func() {
				for _, e := range rec.events {
					if match(e) {
						result, found = e, true
						break
					}
				}
			})
			return found
		})
		if result.Err != nil {
			t.Fatalf("%s: %v", what, result.Err)
		}
		return result
	}
	await("website data page load", func(e platform.WebViewEvent) bool {
		return e.Kind == platform.WebViewEventLoad
	})
	var req uint64
	check(func(js string) string {
		req++
		onMain(t, func() { command(platform.WebViewCommand{Kind: platform.WebViewCmdEval, JS: js, ReqID: req}) })
		return await("website data eval", func(e platform.WebViewEvent) bool {
			return e.Kind == platform.WebViewEventEval && e.ReqID == req
		}).Result
	})
}

func requireWebsiteData(t *testing.T, eval func(string) string, value string) {
	t.Helper()
	want := `[null,""]`
	if value != "" {
		want = fmt.Sprintf(`[%q,"ambi_adr013=%s"]`, value, value)
	}
	if got := eval(readWebsiteData); got != want {
		t.Fatalf("website data = %s, want %s", got, want)
	}
}

func TestGUIWebViewWebsiteData(t *testing.T) {
	requireGUI(t)
	if !inWebsiteDataTestBundle(t) {
		return
	}
	address := websiteDataServer(t)
	t.Cleanup(func() { clearWebsiteDataForTest(t) })
	clearWebsiteDataForTest(t)
	withWebsiteDataView(t, address, platform.WebViewConfig{}, func(eval func(string) string) {
		eval(`writeData("persistent")`)
		requireWebsiteData(t, eval, "persistent")
	})
	withWebsiteDataView(t, address, nil, func(eval func(string) string) {
		requireWebsiteData(t, eval, "persistent")
	})
	withWebsiteDataView(t, address, platform.WebViewConfig{Ephemeral: true}, func(eval func(string) string) {
		requireWebsiteData(t, eval, "")
		eval(`writeData("ephemeral")`)
		requireWebsiteData(t, eval, "ephemeral")
		withWebsiteDataView(t, address, nil, func(eval func(string) string) {
			requireWebsiteData(t, eval, "persistent")
		})
		clearWebsiteDataForTest(t)
		requireWebsiteData(t, eval, "ephemeral")
	})
	withWebsiteDataView(t, address, nil, func(eval func(string) string) {
		requireWebsiteData(t, eval, "")
	})
}

func TestGUIWebViewWebsiteDataAcrossProcesses(t *testing.T) {
	requireGUI(t)
	if !inWebsiteDataTestBundle(t) {
		return
	}
	address := websiteDataServer(t)
	t.Cleanup(func() { clearWebsiteDataForTest(t) })
	clearWebsiteDataForTest(t)
	bin, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for _, role := range []string{"write", "read"} {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		cmd := exec.CommandContext(ctx, bin, "-test.run=^TestGUIWebViewWebsiteDataChild$")
		cmd.Env = append(os.Environ(), "AMBI_WEBSITE_DATA_ROLE="+role, "AMBI_WEBSITE_DATA_URL="+address)
		out, err := cmd.CombinedOutput()
		cancel()
		if err != nil {
			t.Fatalf("%s child: %v\n%s", role, err, out)
		}
	}
}

func TestGUIWebViewWebsiteDataChild(t *testing.T) {
	role := os.Getenv("AMBI_WEBSITE_DATA_ROLE")
	if role == "" {
		t.Skip("only run by the cross-process website data test")
	}
	requireGUI(t)
	requireWebsiteDataTestBundle(t)
	withWebsiteDataView(t, os.Getenv("AMBI_WEBSITE_DATA_URL"), nil, func(eval func(string) string) {
		switch role {
		case "write":
			eval(`writeData("persistent")`)
		case "read":
		default:
			t.Fatalf("unexpected child role %q", role)
		}
		requireWebsiteData(t, eval, "persistent")
	})
}

func TestGUIWebViewOccludedCommitGeometry(t *testing.T) {
	requireGUI(t)
	w := openWindow(t, platform.WindowOptions{Title: "WebView occluded commit", Width: 300, Height: 200, Hidden: true}, &recorder{})
	onMain(t, func() {
		initial := platform.HostSpec{
			ID: "web", Kind: platform.HostWebView, Mode: platform.HostLive,
			Rect:   platform.Rect{X: 10, Y: 20, W: 180, H: 120},
			Clip:   platform.Rect{X: 10, Y: 50, W: 150, H: 90},
			Config: platform.WebViewConfig{Ephemeral: true},
		}
		moved := initial
		moved.Rect.X, moved.Clip.X = 40, 50
		replaced := moved
		replaced.Config = platform.WebViewConfig{Script: "void 0", Ephemeral: true}
		hidden := moved
		hidden.Mode, hidden.Clip = platform.HostHidden, platform.Rect{}
		for _, tc := range []struct {
			name           string
			before, commit []platform.HostSpec
			destroyed      bool
		}{
			{"move", []platform.HostSpec{moved}, []platform.HostSpec{moved}, false},
			{"first absent frame", nil, []platform.HostSpec{hidden}, false},
			{"destroy", nil, nil, true},
			{"replace", []platform.HostSpec{replaced}, []platform.HostSpec{replaced}, true},
		} {
			type geometry struct {
				spec              platform.HostSpec
				container, view   nsRect
				hidden, destroyed bool
			}
			var expected geometry
			for _, rollback := range []bool{true, false} {
				w.SyncHosts(nil)
				w.SyncHosts([]platform.HostSpec{initial})
				old := w.webHosts[initial.ID]
				if rollback {
					w.BeginHostFrame(tc.before)(false)
				}
				w.SyncHosts(tc.commit)
				got := geometry{destroyed: old.view == 0}
				if h := w.webHosts[initial.ID]; h != nil {
					got.spec = h.spec
					got.hidden = sendBool(h.container, "isHidden")
					got.container, got.view = msgRect(h.container, sel("frame")), msgRect(h.view, sel("frame"))
				}
				if got.destroyed != tc.destroyed || (!rollback && got != expected) {
					t.Errorf("%s (rollback=%v): geometry %+v, legacy %+v", tc.name, rollback, got, expected)
				}
				expected = got
			}
		}
	})
}

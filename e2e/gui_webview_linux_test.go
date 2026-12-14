//go:build linux && !android && (amd64 || arm64)

package e2e

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"os"
	"os/exec"
	"testing"
	"time"

	"github.com/linuxsong/ambi/agent"
	"github.com/linuxsong/ambi/internal/inputinject"
	"github.com/linuxsong/ambi/internal/platform/linuxwpe"
)

func waitStatusLabel(t *testing.T, a *app, want string, timeout time.Duration) agent.ObserveResult {
	t.Helper()
	deadline := time.Now().Add(timeout)
	var last string
	for {
		obs := a.observe(t)
		if n := obs.Tree.Find("fixture/status"); n != nil {
			last = n.Label
			if n.Label == want {
				return obs
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("status label = %q, want %q after %v", last, want, timeout)
		}
		time.Sleep(30 * time.Millisecond)
	}
}

func sampleAt(t *testing.T, img image.Image, obs agent.ObserveResult, res agent.ScreenshotResult, lx, ly float64) color.NRGBA {
	t.Helper()
	sx := float64(res.Width) / float64(obs.Tree.Bounds[2])
	sy := float64(res.Height) / float64(obs.Tree.Bounds[3])
	x := int(lx * sx)
	y := int(ly * sy)
	if !(image.Point{X: x, Y: y}).In(img.Bounds()) {
		t.Fatalf("sample (%d,%d) outside screenshot %v", x, y, img.Bounds())
	}
	return color.NRGBAModel.Convert(img.At(x, y)).(color.NRGBA)
}

// TestGUIWebViewLinuxComposited opens a real Wayland or X11 window backed by
// WPEPlatform 2.54+ and verifies end-to-end composited rendering: live WebView
// pixels, rounded-corner clipping, self-drawn overlay compositing above the
// WebView with zero airspace, and Private redaction in Agent screenshots.
func TestGUIWebViewLinuxComposited(t *testing.T) {
	if os.Getenv("AMBI_GUI_TESTS") != "1" {
		t.Skip("set AMBI_GUI_TESTS=1 to open real windows")
	}
	if _, err := linuxwpe.LoadRuntime(); err != nil {
		if os.Getenv("AMBI_WPE_GUI_STRICT") == "1" {
			t.Fatalf("WPEPlatform 2.54+ unavailable under AMBI_WPE_GUI_STRICT=1: %v", err)
		}
		t.Skipf("WPEPlatform 2.54+ unavailable: %v", err)
	}

	a := start(t, "e2e/testdata/webview_composited", t.TempDir())
	if _, err := a.c.Hello(agent.HelloParams{Client: "linux-wpe-e2e", Capabilities: []string{agent.CapSensitive}}); err != nil {
		t.Fatal(err)
	}
	obs := waitStatusLabel(t, a, "loaded:2 err:0", 15*time.Second)

	// Wait briefly until at least one non-blank frame has been composited into
	// the GPU scene (OnLoad Finished can arrive right before the first SHM buffer).
	var img image.Image
	var res agent.ScreenshotResult
	stage := obs.Tree.Find("fixture/stage")
	if stage == nil {
		t.Fatal("missing fixture/stage node")
	}
	deadline := time.Now().Add(10 * time.Second)
	for {
		var err error
		res, err = a.c.Screenshot(agent.ScreenshotParams{})
		if err != nil {
			t.Fatal(err)
		}
		img, err = png.Decode(bytes.NewReader(res.PNG))
		if err != nil {
			t.Fatal(err)
		}
		// Uncovered green WebView area to the left of the centered red overlay.
		greenPx := sampleAt(t, img, obs, res, float64(stage.Bounds[0])+28, float64(stage.Bounds[1])+60)
		if greenPx.G >= 120 && int(greenPx.G) >= int(greenPx.R)+50 && int(greenPx.G) >= int(greenPx.B)+50 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("public WebView uncovered pixel = %v; want green (#2ba442)", greenPx)
		}
		time.Sleep(50 * time.Millisecond)
	}

	// 1. Rounded-corner clipping: top-left corner (2px inset inside 24px radius)
	// must show the blue stage background (#1e40af), not WebView green.
	cornerPx := sampleAt(t, img, obs, res, float64(stage.Bounds[0])+2, float64(stage.Bounds[1])+2)
	if cornerPx.B < 120 || int(cornerPx.B) < int(cornerPx.G)+50 {
		t.Fatalf("rounded corner pixel = %v; want blue stage background (#1e40af)", cornerPx)
	}

	// 2. Zero airspace overlay: centered self-drawn red card (#dc2626) sits on top
	// of the live WebView.
	overlay := obs.Tree.Find("fixture/stage/overlay")
	if overlay == nil {
		t.Fatal("missing fixture/stage/overlay node")
	}
	overlayPx := sampleAt(t, img, obs, res,
		float64(overlay.Bounds[0])+float64(overlay.Bounds[2])/2,
		float64(overlay.Bounds[1])+float64(overlay.Bounds[3])/2)
	if overlayPx.R < 160 || int(overlayPx.R) < int(overlayPx.G)+80 || int(overlayPx.R) < int(overlayPx.B)+80 {
		t.Fatalf("overlay center pixel = %v; want red (#dc2626)", overlayPx)
	}

	// 3. Private redaction: magenta (#df20ae) WebView inside Private() must not
	// leak into the Agent screenshot even with Sensitive capability.
	priv := obs.Tree.Find("fixture/private/web")
	if priv == nil {
		t.Fatal("missing fixture/private/web node")
	}
	privPx := sampleAt(t, img, obs, res,
		float64(priv.Bounds[0])+float64(priv.Bounds[2])/2,
		float64(priv.Bounds[1])+float64(priv.Bounds[3])/2)
	if privPx.R > 150 && privPx.B > 110 && privPx.G < 100 {
		t.Fatalf("private WebView pixels disclosed to Agent screenshot: %v", privPx)
	}
}

// TestGUIWebViewLinuxFallback verifies graceful degradation when WPEPlatform
// 2.54+ is unavailable (forced via AMBI_WPE_DISABLE=1): both WebViews report
// OnLoad{Err != nil}, the window stays live, and Agent screenshots succeed.
func TestGUIWebViewLinuxFallback(t *testing.T) {
	bin := build(t, "e2e/testdata/webview_composited")
	cmd := exec.Command(bin, t.TempDir())
	cmd.Env = append(os.Environ(), "AMBI_AGENT=stdio", "AMBI_WPE_DISABLE=1")
	a := launch(t, cmd)
	if _, err := a.c.Hello(agent.HelloParams{Client: "linux-wpe-fallback", Capabilities: []string{agent.CapSensitive}}); err != nil {
		t.Fatal(err)
	}
	waitStatusLabel(t, a, "loaded:0 err:2", 10*time.Second)

	res, err := a.c.Screenshot(agent.ScreenshotParams{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := png.Decode(bytes.NewReader(res.PNG)); err != nil {
		t.Fatalf("decode fallback screenshot: %v", err)
	}
}

func waitNode(t *testing.T, a *app, id string, wantPresent bool, timeout time.Duration) agent.ObserveResult {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for {
		obs := a.observe(t)
		present := obs.Tree.Find(id) != nil
		if present == wantPresent {
			return obs
		}
		if time.Now().After(deadline) {
			t.Fatalf("node %q present=%v, want %v after %v", id, present, wantPresent, timeout)
		}
		time.Sleep(30 * time.Millisecond)
	}
}

// TestGUIWebViewLinuxPopupsAndInput exercises a live X11 window backed by
// WPEPlatform 2.54+ using real XTest pointer/keyboard input:
//   - clicking <select> opens ambi's Anchored option menu layer (fixture/web/options)
//     and choosing "Cherry" updates the page DOM via window.ambi.postMessage;
//   - right-clicking a link opens ambi's Anchored context menu layer (fixture/web/menu)
//     and Escape dismisses it cleanly;
//   - clicking and typing into a page <input> updates its value via the live input path.
func TestGUIWebViewLinuxPopupsAndInput(t *testing.T) {
	if os.Getenv("AMBI_GUI_TESTS") != "1" {
		t.Skip("set AMBI_GUI_TESTS=1 to open real windows")
	}
	if _, err := linuxwpe.LoadRuntime(); err != nil {
		if os.Getenv("AMBI_WPE_GUI_STRICT") == "1" {
			t.Fatalf("WPEPlatform 2.54+ unavailable under AMBI_WPE_GUI_STRICT=1: %v", err)
		}
		t.Skipf("WPEPlatform 2.54+ unavailable: %v", err)
	}
	a := start(t, "e2e/testdata/webview_stage3", t.TempDir())
	if _, err := a.c.Hello(agent.HelloParams{Client: "linux-wpe-stage3", Capabilities: []string{agent.CapInteract, agent.CapSensitive}}); err != nil {
		t.Fatal(err)
	}
	obs := waitStatusLabel(t, a, "loaded:1 err:0 sel:apple txt: clicks:0", 15*time.Second)

	web := obs.Tree.Find("fixture/web")
	if web == nil {
		t.Fatal("missing fixture/web node")
	}
	wx, wy := web.Bounds[0], web.Bounds[1]

	// Focus the window directly (no window manager in Xvfb).
	x := a.injector(t)
	x.SetKeyGap(15 * time.Millisecond)
	mustInject(t, x.Activate())
	clickAt := func(px, py float32, btn inputinject.Button) {
		t.Helper()
		mustInject(t, x.Click(px, py, btn))
	}

	// 1. Click <select id="fruit"> inside the WebView -> ambi option menu opens.
	clickAt(wx+90, wy+74, inputinject.ButtonLeft)
	obs = waitNode(t, a, "fixture/web/options", true, 5*time.Second)
	opt2 := obs.Tree.Find("fixture/web/options/opt2")
	if opt2 == nil || opt2.Label != "Cherry" {
		t.Fatalf("fixture/web/options/opt2 = %+v, want Cherry", opt2)
	}
	// Click "Cherry" in ambi's Anchored popup layer -> page DOM updates & popup closes.
	clickNode(t, x, opt2)
	waitNode(t, a, "fixture/web/options", false, 5*time.Second)
	waitStatusLabel(t, a, "loaded:1 err:0 sel:cherry txt: clicks:0", 5*time.Second)

	// 2. Right-click link #lnk inside the WebView -> ambi context menu opens.
	clickAt(wx+60, wy+132, inputinject.ButtonRight)
	obs = waitNode(t, a, "fixture/web/menu", true, 5*time.Second)
	menuNode := obs.Tree.Find("fixture/web/menu")
	if menuNode == nil || menuNode.Role != "menu" {
		t.Fatalf("fixture/web/menu = %+v, want Role=menu", menuNode)
	}
	// Press Escape to dismiss the context menu.
	mustInject(t, x.Key(inputinject.KeyEscape, 0))
	waitNode(t, a, "fixture/web/menu", false, 5*time.Second)

	// 3. Click <input id="txt"> inside the WebView and type "hello" via XTest.
	clickAt(wx+90, wy+194, inputinject.ButtonLeft)
	time.Sleep(100 * time.Millisecond)
	mustInject(t, x.Text("hello"))
	waitStatusLabel(t, a, "loaded:1 err:0 sel:cherry txt:hello clicks:0", 5*time.Second)
}

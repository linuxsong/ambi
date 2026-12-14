//go:build darwin && !ios && arm64

package e2e

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"testing"
	"time"

	"github.com/linuxsong/ambi/agent"
)

func TestGUIWebViewAgentScreenshot(t *testing.T) {
	a := start(t, "e2e/testdata/webview", t.TempDir())
	if _, err := a.c.Hello(agent.HelloParams{Client: "webview-test", Capabilities: []string{agent.CapSensitive}}); err != nil {
		t.Fatal(err)
	}
	var obs agent.ObserveResult
	deadline := time.Now().Add(10 * time.Second)
	for {
		obs = a.observe(t)
		if n := obs.Tree.Find("fixture/status"); n != nil && n.Label == "loaded: 2" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("both WebView pages did not load")
		}
		time.Sleep(25 * time.Millisecond)
	}
	res, err := a.c.Screenshot(agent.ScreenshotParams{})
	if err != nil {
		t.Fatal(err)
	}
	img, err := png.Decode(bytes.NewReader(res.PNG))
	if err != nil {
		t.Fatal(err)
	}
	px := func(id string) color.NRGBA {
		t.Helper()
		n := obs.Tree.Find(id)
		if n == nil {
			t.Fatalf("missing node %s", id)
		}
		sx, sy := float64(res.Width)/float64(obs.Tree.Bounds[2]), float64(res.Height)/float64(obs.Tree.Bounds[3])
		x := int(float64(n.Bounds[0]+n.Bounds[2]/2) * sx)
		y := int(float64(n.Bounds[1]+n.Bounds[3]/2) * sy)
		if !(image.Point{X: x, Y: y}).In(img.Bounds()) {
			t.Fatalf("%s center (%d,%d) lies outside screenshot %v", id, x, y, img.Bounds())
		}
		return color.NRGBAModel.Convert(img.At(x, y)).(color.NRGBA)
	}
	if c := px("fixture/public"); c.G < 120 || int(c.G) < int(c.R)+50 || int(c.G) < int(c.B)+50 {
		t.Fatalf("public WebView center = %v; want green", c)
	}
	if c := px("fixture/private/web"); c.R > 150 && c.B > 110 && c.G < 100 {
		t.Fatalf("private WebView pixels disclosed to Sensitive Agent: %v", c)
	}
}

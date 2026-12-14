package main

import (
	"fmt"
	"log"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"github.com/linuxsong/ambi/ui"
)

type view struct {
	page   string
	loaded int
	errs   int
	sel    string
	txt    string
	clicks int
}

func (v *view) Render(*ui.Cx) ui.Element {
	pageURL := v.page
	return ui.Div().ID("fixture").Column().Padding(10).Gap(8).
		Child(ui.Div().Row().Gap(8).AlignItems(ui.Center).
			Child(ui.Button("host-btn", "Ambi Host Button").OnClick(func(*ui.Cx) { v.clicks++ })).
			Child(ui.Text(fmt.Sprintf("loaded:%d err:%d sel:%s txt:%s clicks:%d", v.loaded, v.errs, v.sel, v.txt, v.clicks)).ID("status"))).
		Child(ui.WebView("web").Label("Ambi Stage3 WebView").Ephemeral().Width(420).Height(260).
			AllowNavigation(func(u string) bool { return strings.HasPrefix(u, pageURL) }).
			URL(pageURL).
			OnLoad(func(_ *ui.Cx, ev ui.WebLoad) {
				if ev.Err != nil {
					v.errs++
					return
				}
				v.loaded++
			}).
			OnMessage(func(_ *ui.Cx, m ui.WebMessage) {
				if val, ok := strings.CutPrefix(m.Data, "sel:"); ok {
					v.sel = val
				} else if val, ok := strings.CutPrefix(m.Data, "txt:"); ok {
					v.txt = val
				}
			}))
}

func main() {
	dir := os.Args[1]
	path := filepath.Join(dir, "stage3.html")
	html := `<!doctype html>
<html lang="en">
<head><meta charset="utf-8"><title>Ambi Stage3 Page</title></head>
<body style="margin:0;padding:0;background:#ffffff;font:14px sans-serif">
  <h1 style="position:fixed;left:16px;top:6px;margin:0;font-size:18px">Ambi WPE Accessibility Heading</h1>
  <button id="webbtn" style="position:fixed;left:280px;top:8px;height:28px">Ambi Web DOM Button</button>
  <select id="fruit" style="position:fixed;left:20px;top:56px;width:180px;height:36px">
    <option value="apple">Apple</option>
    <option value="banana" disabled>Banana</option>
    <option value="cherry">Cherry</option>
  </select>
  <a id="lnk" href="#linked" style="position:fixed;left:20px;top:116px;display:inline-block;padding:8px 14px;background:#eef">Linked Page</a>
  <input id="txt" type="text" style="position:fixed;left:20px;top:176px;width:240px;height:36px">
  <script>
    const sel = document.getElementById('fruit');
    const txt = document.getElementById('txt');
    sel.addEventListener('change', () => window.ambi.postMessage('sel:' + sel.value));
    txt.addEventListener('input', () => window.ambi.postMessage('txt:' + txt.value));
  </script>
</body>
</html>`
	if err := os.WriteFile(path, []byte(html), 0o600); err != nil {
		log.Fatal(err)
	}
	v := &view{
		page: (&url.URL{Scheme: "file", Path: path}).String(),
		sel:  "apple",
	}
	if err := ui.Run(ui.AppOptions{}, func(a *ui.App) {
		a.SetAgentCapability(ui.Interact | ui.Sensitive)
		a.OpenWindow(ui.WindowOptions{Title: "WebView Stage 3 Linux test", Width: 460, Height: 340}, v)
	}); err != nil {
		log.Fatal(err)
	}
}

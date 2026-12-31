//go:build windows && amd64

package win32

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/linuxsong/ambi/internal/platform"
)

const win32UIANativeStage2B2WebViewClientEnv = "AMBI_WIN32_UIA_STAGE2B2_WV_CLIENT"

type stage2B2WebViewFixture struct {
	HWND      uintptr `json:"hwnd"`
	Container uintptr `json:"container"`
}

func stage2B2HasWebButton(nodes []stage2B2WalkNode) bool {
	for _, n := range nodes {
		if n.Name == "Web Action" || n.AutoID == "web-btn" {
			return true
		}
	}
	return false
}

func TestWin32UIANativeStage2B2RealWebView2EmbeddingDedupE2E(t *testing.T) {
	if raw := os.Getenv(win32UIANativeStage2B2WebViewClientEnv); raw != "" {
		runStage2B2WebViewClient(t, raw)
		return
	}
	requireWebView2(t)
	t.Setenv("AMBI_WIN32_UIA", "1")
	t.Setenv("AMBI_ACCESSKIT", "")

	prevListen := uiaClientsListening
	uiaClientsListening = func() bool { return true }
	t.Cleanup(func() { uiaClientsListening = prevListen })

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprint(w, `<!doctype html><html><head><title>UIA WV2</title></head><body><h1>Hello UIA</h1><button id="web-btn">Web Action</button></body></html>`)
	}))
	defer server.Close()

	pRaw, err := New()
	if err != nil {
		t.Fatal(err)
	}
	p := pRaw.(*plat)
	installSkipDisconnectAllGuard(t, p)

	rec := &webViewRecorder{}
	var mainWin *window
	bounds := platform.Rect{X: 20, Y: 50, W: 320, H: 200}
	liveSpec := platform.HostSpec{ID: "wv", Kind: platform.HostWebView, Mode: platform.HostLive, Rect: bounds, Clip: bounds}
	axRoot := &platform.AXNode{
		ID: "win", Role: "window", Label: "Stage2B2 WV2", W: 480, H: 360, Checked: -1,
		Children: []*platform.AXNode{
			{ID: "native-btn", Role: "button", Label: "NativeBtn", Actions: []string{"press", "focus"}, Focused: true, X: 20, Y: 10, W: 100, H: 28, Checked: -1},
			{ID: "wv", Role: "webview", Label: "EmbeddedWeb", X: 20, Y: 50, W: 320, H: 200, Checked: -1},
			{ID: "after", Role: "button", Label: "AfterBtn", X: 20, Y: 270, W: 100, H: 28, Checked: -1},
		},
	}

	ready := make(chan stage2B2WebViewFixture, 1)
	errCh := make(chan error, 4)
	go func() {
		errCh <- p.Run(func() {
			wRaw, err := p.NewWindow(platform.WindowOptions{
				Title: "Stage2B2 WV2 Host", Width: 480, Height: 360, Hidden: false,
			}, rec)
			if err != nil {
				errCh <- err
				p.Quit()
				return
			}
			mainWin = wRaw.(*window)
			mainWin.SetAccessibility(axRoot)
			mainWin.SyncHosts([]platform.HostSpec{liveSpec})
			if err := mainWin.HostCommand("wv", platform.WebViewCommand{Kind: platform.WebViewCmdNavigate, URL: server.URL}); err != nil {
				errCh <- err
				p.Quit()
				return
			}
			mainWin.Activate()
			var container uintptr
			if h := mainWin.webHosts["wv"]; h != nil {
				container = h.container
			}
			ready <- stage2B2WebViewFixture{HWND: mainWin.hwnd, Container: container}
		})
	}()

	var fix stage2B2WebViewFixture
	select {
	case fix = <-ready:
	case err := <-errCh:
		t.Fatalf("host startup failed: %v", err)
	case <-time.After(15 * time.Second):
		p.Quit()
		t.Fatal("host startup timed out")
	}

	waitHostCond := func(desc string, cond func() bool) error {
		deadline := time.Now().Add(15 * time.Second)
		for time.Now().Before(deadline) {
			ok := false
			done := make(chan struct{})
			p.Post(func() {
				ok = cond()
				close(done)
			})
			<-done
			if ok {
				return nil
			}
			time.Sleep(25 * time.Millisecond)
		}
		return fmt.Errorf("timed out waiting for %s (%s)", desc, rec.dump())
	}

	// Wait for initial WebView2 load so the DOM accessibility tree is live.
	if err := waitHostCond("initial WebView2 ready and loaded", func() bool {
		h := mainWin.webHosts["wv"]
		return h != nil && h.session.isReady() && rec.saw(platform.WebViewEventLoad, func(ev platform.WebViewEvent) bool {
			return ev.Err == nil
		})
	}); err != nil {
		p.Post(func() { mainWin.Close(); p.Quit() })
		<-errCh
		t.Fatal(err)
	}

	rawFix, err := json.Marshal(fix)
	if err != nil {
		p.Post(func() { mainWin.Close(); p.Quit() })
		<-errCh
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestWin32UIANativeStage2B2RealWebView2EmbeddingDedupE2E$", "-test.v")
	cmd.WaitDelay = 5 * time.Second
	cmd.Env = append(os.Environ(), win32UIANativeStage2B2WebViewClientEnv+"="+string(rawFix))
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		p.Post(func() { mainWin.Close(); p.Quit() })
		<-errCh
		t.Fatal(err)
	}
	cmd.Stderr = cmd.Stdout
	stdin, err := cmd.StdinPipe()
	if err != nil {
		p.Post(func() { mainWin.Close(); p.Quit() })
		<-errCh
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		p.Post(func() { mainWin.Close(); p.Quit() })
		<-errCh
		t.Fatal(err)
	}

	var childLog strings.Builder
	scanner := bufio.NewScanner(stdout)
	for scanner.Scan() {
		line := scanner.Text()
		childLog.WriteString(line)
		childLog.WriteByte('\n')
		tag, ok := strings.CutPrefix(line, "SYNC:")
		if !ok {
			continue
		}
		reply := "OK\n"
		postSync := func(fn func()) {
			done := make(chan struct{})
			p.Post(func() {
				defer close(done)
				fn()
			})
			<-done
		}
		waitFlushed := func() error {
			return waitHostCond("wmAmbiAX flush", func() bool {
				b := mainWin.ax.adapter.(*uiaBridge)
				return !b.Pending() && !mainWin.ax.rootChanged && !mainWin.ax.updateNeeded && !p.axFlushPosted
			})
		}
		switch tag {
		case "FLUSH_LIVE":
			if err := waitFlushed(); err != nil {
				reply = "ERR:" + err.Error() + "\n"
			}
		case "TEST_FOCUS":
			postSync(func() {
				h := mainWin.webHosts["wv"]
				b := mainWin.ax.adapter.(*uiaBridge)
				mainWin.webFocused = h
				var foc uintptr
				rootBN := &uiaBridgeNode{bridge: b, rec: b.tree.root}
				if hr := rootBN.getFocus(&foc); hr != 0 || foc != 0 {
					reply = fmt.Sprintf("ERR:getFocus while webFocused=(%#x,%#x)\n", hr, foc)
					return
				}
				mainWin.webFocused = nil
				mainWin.webMenuFocus = menuWebFocusBorrowed
				if hr := rootBN.getFocus(&foc); hr != 0 || foc != 0 {
					reply = fmt.Sprintf("ERR:getFocus while menuWebFocusBorrowed=(%#x,%#x)\n", hr, foc)
					return
				}
				mainWin.webMenuFocus = menuWebFocusIdle
			})
		case "HIDE":
			postSync(func() {
				s := liveSpec
				s.Mode = platform.HostHidden
				mainWin.SyncHosts([]platform.HostSpec{s})
			})
			if err := waitFlushed(); err != nil {
				reply = "ERR:" + err.Error() + "\n"
			}
		case "SHOW":
			postSync(func() {
				mainWin.SyncHosts([]platform.HostSpec{liveSpec})
			})
			if err := waitFlushed(); err != nil {
				reply = "ERR:" + err.Error() + "\n"
			}
		case "SNAPSHOT":
			snapSpec := liveSpec
			snapSpec.Mode = platform.HostSnapshot
			snapSpec.Occlude = bounds
			postSync(func() {
				mainWin.SyncHosts([]platform.HostSpec{snapSpec})
			})
			if err := waitHostCond("WebView2 snapshot ready", func() bool {
				h := mainWin.webHosts["wv"]
				return h != nil && h.snapshot != nil && h.snapshot.ready
			}); err != nil {
				reply = "ERR:" + err.Error() + "\n"
			} else {
				postSync(func() {
					if end := mainWin.BeginHostFrame([]platform.HostSpec{snapSpec}); end != nil {
						end(true)
					}
				})
				if err := waitFlushed(); err != nil {
					reply = "ERR:" + err.Error() + "\n"
				}
			}
		case "CLOSE_HOST":
			postSync(func() {
				if err := mainWin.HostCommand("wv", platform.WebViewCommand{Kind: platform.WebViewCmdClose}); err != nil {
					reply = "ERR:" + err.Error() + "\n"
				}
			})
			if reply == "OK\n" {
				if err := waitFlushed(); err != nil {
					reply = "ERR:" + err.Error() + "\n"
				}
			}
		case "RESTART_HOST":
			postSync(func() {
				mainWin.SyncHosts([]platform.HostSpec{liveSpec})
				if err := mainWin.HostCommand("wv", platform.WebViewCommand{Kind: platform.WebViewCmdNavigate, URL: server.URL}); err != nil {
					reply = "ERR:" + err.Error() + "\n"
				}
			})
			var newC uintptr
			if err := waitHostCond("restarted WebView2 ready and loaded", func() bool {
				h := mainWin.webHosts["wv"]
				if h != nil && h.session.isReady() && h.container != 0 && h.container != fix.Container {
					newC = h.container
					return true
				}
				return false
			}); err != nil {
				reply = "ERR:" + err.Error() + "\n"
			} else if err := waitFlushed(); err != nil {
				reply = "ERR:" + err.Error() + "\n"
			} else {
				reply = fmt.Sprintf("OK:%d\n", newC)
			}
		}
		_, _ = io.WriteString(stdin, reply)
	}
	_ = stdin.Close()
	clientErr := cmd.Wait()

	closed := make(chan struct{})
	p.Post(func() {
		if mainWin != nil {
			mainWin.Close()
		}
		p.Quit()
		close(closed)
	})
	<-closed
	if err := <-errCh; err != nil {
		t.Fatalf("plat.Run error: %v", err)
	}
	if clientErr != nil {
		t.Fatalf("real WebView2 E2E subprocess failed: %v\n%s", clientErr, childLog.String())
	}
	uiaDrainPools(t)
	if active, qLen, qQuar := uiaNodePool.activeCount(), p.uia.disconnectQueue.len(), p.uia.disconnectQueue.quarantinedLen(); active != 0 || qLen != 0 || qQuar != 0 {
		t.Fatalf("leak after real WebView2 E2E: active=%d queue=%d quarantine=%d", active, qLen, qQuar)
	}
}

func runStage2B2WebViewClient(t *testing.T, raw string) {
	t.Helper()
	var fix stage2B2WebViewFixture
	if err := json.Unmarshal([]byte(raw), &fix); err != nil {
		t.Fatal(err)
	}
	client, err := newUIAClient()
	if err != nil {
		t.Fatal(err)
	}
	defer client.close()

	rawWalker := stage2B2GetRawWalker(t, client)
	defer rawWalker.release()

	root, err := client.elementFromHandle(fix.HWND)
	if err != nil {
		t.Fatalf("ElementFromHandle: %v", err)
	}
	defer root.release()

	stdinReader := bufio.NewReader(os.Stdin)
	syncHost := func(tag string) string {
		t.Helper()
		fmt.Printf("SYNC:%s\n", tag)
		line, err := stdinReader.ReadString('\n')
		if err != nil {
			t.Fatalf("sync %s: %v (got %q)", tag, err, line)
		}
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "ERR:") {
			t.Fatalf("host %s failed: %s", tag, line)
		}
		return line
	}

	waitLiveWeb := func(wantContainer uintptr) {
		t.Helper()
		deadline := time.Now().Add(15 * time.Second)
		for time.Now().Before(deadline) {
			nodes := stage2B2WalkWithWalker(rawWalker, root)
			cnt := stage2B2CountHWND(nodes, wantContainer)
			hasWVFallback := stage2B2HasAutoID(nodes, "wv")
			hasBtn := stage2B2HasWebButton(nodes)
			if cnt == 1 && !hasWVFallback && hasBtn {
				return
			}
			time.Sleep(100 * time.Millisecond)
		}
		nodes := stage2B2WalkWithWalker(rawWalker, root)
		t.Fatalf("live WebView2 UIA invariant failed: container=%#x count=%d hasFallback=%v hasWebBtn=%v nodes=%+v",
			wantContainer, stage2B2CountHWND(nodes, wantContainer), stage2B2HasAutoID(nodes, "wv"), stage2B2HasWebButton(nodes), nodes)
	}

	// 1. Live WebView2: exactly one container HWND, zero fallback Pane, DOM button reachable.
	syncHost("FLUSH_LIVE")
	waitLiveWeb(fix.Container)

	// 2. Focus mutex.
	syncHost("TEST_FOCUS")

	// 3. HostHidden -> fallback Pane, zero container HWND.
	syncHost("HIDE")
	nodes := stage2B2WalkWithWalker(rawWalker, root)
	if !stage2B2HasAutoID(nodes, "wv") || stage2B2CountHWND(nodes, fix.Container) != 0 {
		t.Fatalf("HostHidden did not fall back cleanly: count=%d hasFallback=%v", stage2B2CountHWND(nodes, fix.Container), stage2B2HasAutoID(nodes, "wv"))
	}

	// 4. Restore HostLive -> single container HWND again.
	syncHost("SHOW")
	waitLiveWeb(fix.Container)

	// 5. HostSnapshot composited -> container hidden, fallback Pane restored.
	syncHost("SNAPSHOT")
	nodes = stage2B2WalkWithWalker(rawWalker, root)
	if !stage2B2HasAutoID(nodes, "wv") || stage2B2CountHWND(nodes, fix.Container) != 0 {
		t.Fatalf("HostSnapshot did not fall back cleanly: count=%d hasFallback=%v", stage2B2CountHWND(nodes, fix.Container), stage2B2HasAutoID(nodes, "wv"))
	}

	// 6. WebViewCmdClose -> container destroyed, fallback Pane, zero STA poison.
	syncHost("CLOSE_HOST")
	nodes = stage2B2WalkWithWalker(rawWalker, root)
	if !stage2B2HasAutoID(nodes, "wv") || stage2B2CountHWND(nodes, fix.Container) != 0 {
		t.Fatalf("WebViewCmdClose did not fall back cleanly: count=%d hasFallback=%v", stage2B2CountHWND(nodes, fix.Container), stage2B2HasAutoID(nodes, "wv"))
	}

	// 7. Recreate host (new container HWND) -> exactly one new container HWND, old absent.
	reply := syncHost("RESTART_HOST")
	var newC uintptr
	if _, err := fmt.Sscanf(reply, "OK:%d", &newC); err != nil || newC == 0 {
		t.Fatalf("bad RESTART_HOST reply %q: %v", reply, err)
	}
	waitLiveWeb(newC)
	nodes = stage2B2WalkWithWalker(rawWalker, root)
	if stage2B2CountHWND(nodes, fix.Container) != 0 {
		t.Fatalf("old destroyed WebView2 container %#x lingered in UIA tree", fix.Container)
	}
}

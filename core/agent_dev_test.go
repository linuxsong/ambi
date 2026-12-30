//go:build ambi_dev

package core

import (
	"bufio"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/linuxsong/ambi/internal/corebridge"
)

func TestCoreAmbiDevAutoAttachUnixShadowAppIsolation(t *testing.T) {
	// 1. Empty AMBI_AGENT: early return with zero hooks and zero errors.
	t.Setenv("AMBI_AGENT", "")
	emptyApp := NewApp()
	defer emptyApp.closeApp()
	if emptyApp.agentHookCount.Load() != 0 {
		t.Fatalf("empty AMBI_AGENT attached %d hooks, want 0", emptyApp.agentHookCount.Load())
	}
	if len(emptyApp.errLedger.entries) != 0 {
		t.Fatalf("empty AMBI_AGENT recorded errors: %v", emptyApp.errLedger.entries)
	}

	// 2. Invalid AMBI_AGENT spec: Start fails, srv.Close detaches hook, error recorded.
	t.Setenv("AMBI_AGENT", "invalid-spec://boom")
	badApp := NewApp()
	defer badApp.closeApp()
	if badApp.agentHookCount.Load() != 0 {
		t.Fatalf("invalid AMBI_AGENT leaked %d hook(s), want 0", badApp.agentHookCount.Load())
	}
	if len(badApp.errLedger.entries) == 0 {
		t.Fatal("invalid AMBI_AGENT must record an app error")
	}

	if runtime.GOOS == "js" || runtime.GOOS == "windows" {
		return
	}

	// 3. Valid unix:<path> attaches on public NewApp, isolates shadow apps, and cleans socket on close.
	sockDir, err := os.MkdirTemp("", "ambi-dev-*")
	if err != nil {
		t.Fatalf("MkdirTemp: %v", err)
	}
	defer func() { _ = os.RemoveAll(sockDir) }()
	sockPath := filepath.Join(sockDir, "agent.sock")
	t.Setenv("AMBI_AGENT", "unix:"+sockPath)

	app := NewApp()
	if app.agentHookCount.Load() != 1 {
		app.closeApp()
		t.Fatalf("valid AMBI_AGENT hook count = %d, want 1", app.agentHookCount.Load())
	}
	if len(app.errLedger.entries) != 0 {
		app.closeApp()
		t.Fatalf("valid AMBI_AGENT recorded errors: %v", app.errLedger.entries)
	}

	// 4. Shadow apps created by internal newInitializedApp() call sites must never auto-attach.
	shadowTree := newTreeStore(nil)
	if shadowTree.app.agentHookCount.Load() != 0 {
		app.closeApp()
		t.Fatalf("newTreeStore(nil) shadow app attached %d hooks, want 0", shadowTree.app.agentHookCount.Load())
	}
	verifyTree := newVerifyTreeStore(nil)
	if verifyTree.app.agentHookCount.Load() != 0 {
		app.closeApp()
		t.Fatalf("newVerifyTreeStore(nil) shadow app attached %d hooks, want 0", verifyTree.app.agentHookCount.Load())
	}
	shadowPipe := newFramePipeline(nil, nil)
	if shadowPipe.tree.app.agentHookCount.Load() != 0 {
		app.closeApp()
		t.Fatalf("newFramePipeline(nil, nil) shadow app attached %d hooks, want 0", shadowPipe.tree.app.agentHookCount.Load())
	}
	verifyPipe := newVerifyFramePipeline(nil, nil)
	if verifyPipe.tree.app.agentHookCount.Load() != 0 {
		app.closeApp()
		t.Fatalf("newVerifyFramePipeline(nil, nil) shadow app attached %d hooks, want 0", verifyPipe.tree.app.agentHookCount.Load())
	}
	ownedHeadless := newHeadlessCore(corebridge.HeadlessConfig{Root: Div()})
	if ownedHeadless.app.agentHookCount.Load() != 0 {
		ownedHeadless.Close()
		app.closeApp()
		t.Fatalf("newHeadlessCore owned shadow app attached %d hooks, want 0", ownedHeadless.app.agentHookCount.Load())
	}
	ownedHeadless.Close()

	// 5. Connect to the Unix socket and complete a protocol v2 hello handshake.
	conn, err := net.DialTimeout("unix", sockPath, 2*time.Second)
	if err != nil {
		app.closeApp()
		t.Fatalf("dial unix socket: %v", err)
	}
	defer func() { _ = conn.Close() }()
	_ = conn.SetDeadline(time.Now().Add(2 * time.Second))
	if _, err := conn.Write([]byte("{\"id\":1,\"method\":\"hello\",\"params\":{\"client\":\"dev-test\"}}\n")); err != nil {
		app.closeApp()
		t.Fatalf("write hello: %v", err)
	}

	lineCh := make(chan string, 1)
	errCh := make(chan error, 1)
	go func() {
		line, readErr := bufio.NewReader(conn).ReadString('\n')
		if readErr != nil {
			errCh <- readErr
			return
		}
		lineCh <- line
	}()

	deadline := time.Now().Add(2 * time.Second)
	var respLine string
	for respLine == "" {
		app.drainExternalPosts()
		select {
		case respLine = <-lineCh:
		case readErr := <-errCh:
			app.closeApp()
			t.Fatalf("read hello response: %v", readErr)
		case <-app.extWakeCh:
		case <-time.After(5 * time.Millisecond):
			if time.Now().After(deadline) {
				app.closeApp()
				t.Fatal("timed out waiting for hello response over AMBI_AGENT unix socket")
			}
		}
	}
	if !strings.Contains(respLine, `"ambi.agent/2"`) {
		app.closeApp()
		t.Fatalf("unexpected hello response: %s", respLine)
	}

	// 6. closeApp() triggers OnAppClosing(), closing the listener and removing the socket file.
	app.closeApp()
	if _, statErr := os.Stat(sockPath); !os.IsNotExist(statErr) {
		t.Fatalf("expected unix socket %s to be removed on closeApp, stat err = %v", sockPath, statErr)
	}
}

package e2e

import (
	"bytes"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/linuxsong/ambi/agent"
)

// lockedBuffer collects a child's stderr while the test reads it.
type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// startLifecycle runs e2e/testdata/lifecycle, whose OnQuit writes marker.
func startLifecycle(t *testing.T, extraArgs ...string) (a *app, marker string, stderr *lockedBuffer) {
	t.Helper()
	marker = filepath.Join(t.TempDir(), "quit.txt")
	stderr = &lockedBuffer{}
	args := append(append([]string(nil), extraArgs...), marker)
	cmd := exec.Command(build(t, "e2e/testdata/lifecycle"), args...)
	cmd.Env = append(os.Environ(), "AMBI_AGENT=stdio")
	cmd.Stderr = io.MultiWriter(os.Stderr, stderr)
	a = launch(t, cmd)
	a.hello(t)
	a.observe(t)
	return a, marker, stderr
}

func (a *app) invoke(t *testing.T, action string) {
	t.Helper()
	if _, err := a.c.Invoke(agent.InvokeParams{Action: action}); err != nil {
		t.Fatalf("invoke %s: %v", action, err)
	}
}

func (a *app) windows(t *testing.T) []agent.WindowInfo {
	t.Helper()
	res, err := a.c.Hello(agent.HelloParams{Client: "e2e", Capabilities: []string{agent.CapMutate}})
	if err != nil {
		t.Fatalf("hello: %v", err)
	}
	return res.Windows
}

func (a *app) hidden(t *testing.T) bool {
	t.Helper()
	ws := a.windows(t)
	if len(ws) != 1 {
		t.Fatalf("windows: %+v", ws)
	}
	return ws[0].Hidden
}

func (a *app) label(t *testing.T, id string) string {
	t.Helper()
	n := a.observe(t).Tree.Find(id)
	if n == nil {
		t.Fatalf("missing node %s", id)
	}
	return n.Label
}

// waitExit waits for the application to exit by itself and checks that
// OnQuit ran and nothing was reported on stderr.
func (a *app) waitExit(t *testing.T, marker string, stderr *lockedBuffer, want string) {
	t.Helper()
	err, exited := a.wait(15 * time.Second)
	if !exited {
		t.Fatal("application did not exit")
	}
	if err != nil {
		t.Fatalf("application exited with %v", err)
	}
	got, err := os.ReadFile(marker)
	if err != nil || string(got) != want {
		t.Fatalf("OnQuit wrote %q (%v), want %q", got, err, want)
	}
	if s := stderr.String(); strings.Contains(s, "ambi:") {
		t.Fatalf("errors reported:\n%s", s)
	}
}

// A hidden real window defaults to Read-only for Agents (refusing act and
// Interact+ invoke), and when granted Mutate via SetAgentHiddenWindowCapability
// keeps committing frames while hidden and shows its content again; quitting
// asks OnQuitRequest and runs OnQuit.
func TestLifecycleInWindow(t *testing.T) {
	t.Run("default_hidden_denied", func(t *testing.T) {
		a, _, stderr := startLifecycle(t)
		a.invoke(t, "lifecycle.hide")
		if !a.hidden(t) {
			t.Fatal("window not reported hidden")
		}
		obs := a.observe(t)
		for _, tc := range []struct {
			name string
			run  func() error
		}{
			{"act focus", func() error {
				_, err := a.c.Act(agent.ActParams{Rev: obs.Rev, Target: "fixture/name", Op: agent.OpFocus})
				return err
			}},
			{"invoke bump", func() error {
				_, err := a.c.Invoke(agent.InvokeParams{Action: "lifecycle.bump"})
				return err
			}},
			{"invoke show", func() error {
				_, err := a.c.Invoke(agent.InvokeParams{Action: "lifecycle.show"})
				return err
			}},
		} {
			err := tc.run()
			var ae *agent.Error
			if !errors.As(err, &ae) || ae.Code != agent.ErrDenied {
				t.Fatalf("%s on a hidden window: %v", tc.name, err)
			}
		}
		if s := stderr.String(); strings.Contains(s, "ambi:") {
			t.Fatalf("errors reported:\n%s", s)
		}
	})

	a, marker, stderr := startLifecycle(t, "-hidden-cap=mutate")
	tray := a.label(t, "fixture/tray")
	if (runtime.GOOS == "darwin" || runtime.GOOS == "windows") && tray != "tray: on" {
		t.Fatalf("tray: %q", tray)
	}
	t.Logf("%s", tray)
	a.invoke(t, "lifecycle.pin") // replaces the tray menu
	a.invoke(t, "lifecycle.hide")
	if !a.hidden(t) {
		t.Fatal("window not reported hidden")
	}
	a.invoke(t, "lifecycle.bump")
	if got := a.label(t, "fixture/count"); got != "count: 1" {
		t.Fatalf("hidden window did not commit the update: %q", got)
	}
	time.Sleep(300 * time.Millisecond) // let a hidden window idle (no retries, no errors)
	a.invoke(t, "lifecycle.show")
	if a.hidden(t) {
		t.Fatal("window still reported hidden")
	}
	obs := a.observe(t)
	if _, err := a.c.Act(agent.ActParams{Rev: obs.Rev, Target: "fixture/name", Op: agent.OpFocus}); err != nil {
		t.Fatalf("act on the shown window: %v", err)
	}
	a.invoke(t, "lifecycle.quit")
	if got := a.label(t, "fixture/status"); got != "status: quit refused" {
		t.Fatalf("quit request not refused: %q", got)
	}
	a.invoke(t, "lifecycle.allow_quit")
	a.c.Invoke(agent.InvokeParams{Action: "lifecycle.quit"}) // may lose its answer: the app exits
	a.waitExit(t, marker, stderr, "quit with count 1, visible true")
}

// Without windows the application keeps running and releases the GPU
// device; an Agent opens a window again through an application-level
// action, which then renders on a new device.
func TestLifecycleZeroWindows(t *testing.T) {
	a, marker, stderr := startLifecycle(t)
	a.invoke(t, "lifecycle.close")
	if ws := a.windows(t); len(ws) != 0 {
		t.Fatalf("windows after close: %+v", ws)
	}
	a.invoke(t, "lifecycle.open")
	if ws := a.windows(t); len(ws) != 1 || ws[0].Hidden {
		t.Fatalf("windows after open: %+v", ws)
	}
	a.observe(t) // the new window's first frame
	a.invoke(t, "lifecycle.bump")
	if got := a.label(t, "fixture/count"); got != "count: 1" {
		t.Fatalf("reopened window: %q", got)
	}
	if _, err := a.c.Screenshot(agent.ScreenshotParams{}); err != nil {
		t.Fatal(err)
	}
	a.invoke(t, "lifecycle.allow_quit")
	a.c.Invoke(agent.InvokeParams{Action: "lifecycle.quit"})
	a.waitExit(t, marker, stderr, "quit with count 1, visible true")
}

// SIGTERM quits through OnQuit on Linux (ADR-011).
func TestLifecycleSIGTERM(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("SIGTERM ends the application only on Linux")
	}
	a, marker, stderr := startLifecycle(t)
	a.invoke(t, "lifecycle.bump")
	a.invoke(t, "lifecycle.hide")
	if err := a.cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	a.waitExit(t, marker, stderr, "quit with count 1, visible false")
}

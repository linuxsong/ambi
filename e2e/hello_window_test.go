package e2e

import (
	"flag"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/linuxsong/ambi/agent"
)

func hasSubtestRunFilter() bool {
	f := flag.Lookup("test.run")
	if f == nil {
		return false
	}
	return strings.Contains(f.Value.String(), "/")
}

func TestHelloInWindow(t *testing.T) {
	if os.Getenv("AMBI_GUI_TESTS") != "1" {
		t.Skip("set AMBI_GUI_TESTS=1 to run real-window e2e")
	}

	ran := make(map[string]bool, 2)

	t.Run("agent", func(t *testing.T) {
		ran["agent"] = true

		bin := buildDev(t, "examples/hello")
		proc := launch(t, bin)

		res := hello(t, proc.client)
		if res.Protocol != agent.Protocol {
			t.Fatalf("hello protocol = %q, want %q", res.Protocol, agent.Protocol)
		}

		obs := observe(t, proc.client)
		if obs.Frame == 0 {
			t.Fatalf("expected Frame > 0, got %d", obs.Frame)
		}
		node := obs.Tree.Find("hello")
		if node == nil {
			t.Fatalf("missing \"hello\" node in semantic tree (rev=%d frame=%d)", obs.Rev, obs.Frame)
		}
		if node.Label != "Hello, World!" {
			t.Fatalf("hello node label = %q, want %q", node.Label, "Hello, World!")
		}

		if _, err := proc.client.Invoke(agent.InvokeParams{Action: "hello.quit"}); err != nil {
			t.Fatalf("invoke hello.quit: %v (stderr=%q)", err, proc.stderr.String())
		}

		select {
		case <-proc.done:
			if proc.exitErr != nil {
				t.Fatalf("examples/hello exited with error after hello.quit: %v\nstderr:\n%s",
					proc.exitErr, proc.stderr.String())
			}
		case <-time.After(15 * time.Second):
			t.Fatalf("examples/hello did not exit within 15s after hello.quit\nstderr:\n%s",
				proc.stderr.String())
		}
	})

	t.Run("default-cold-start", func(t *testing.T) {
		ran["default-cold-start"] = true

		bin := build(t, "examples/hello")
		stderr := &syncBuffer{}
		cmd := exec.Command(bin)
		cmd.Stderr = stderr
		if err := cmd.Start(); err != nil {
			t.Fatalf("start %s: %v", bin, err)
		}

		done := make(chan struct{})
		var exitErr error
		go func() {
			exitErr = cmd.Wait()
			close(done)
		}()

		select {
		case <-done:
			t.Fatalf("examples/hello exited during 2s startup grace period: %v\nstderr:\n%s",
				exitErr, stderr.String())
		case <-time.After(2 * time.Second):
		}

		_ = cmd.Process.Signal(os.Interrupt)
		select {
		case <-done:
			return
		case <-time.After(5 * time.Second):
		}
		_ = cmd.Process.Kill()
		<-done
	})

	if !hasSubtestRunFilter() {
		if len(ran) != 2 || !ran["agent"] || !ran["default-cold-start"] {
			t.Fatalf("TestHelloInWindow executed subtests %v, want {agent, default-cold-start}", ran)
		}
	}
}

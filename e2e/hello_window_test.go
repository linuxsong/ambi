package e2e

import (
	"context"
	"errors"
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

func isExpectedInterruptExit(err error) bool {
	if err == nil {
		return true
	}
	ee, ok := errors.AsType[*exec.ExitError](err)
	if !ok || ee.ProcessState == nil {
		return false
	}
	return ee.ExitCode() == -1 && ee.ProcessState.String() == "signal: interrupt"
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

		res := hello(t, proc)
		if res.Protocol != agent.Protocol {
			t.Fatalf("hello protocol = %q, want %q", res.Protocol, agent.Protocol)
		}

		obs := observe(t, proc)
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

		quitDeadline := time.Now().Add(15 * time.Second)
		invokeCtx, cancelInvoke := context.WithDeadline(t.Context(), quitDeadline)
		_, err := proc.client.InvokeContext(invokeCtx, agent.InvokeParams{Action: "hello.quit"})
		cancelInvoke()
		if err != nil {
			t.Fatalf("invoke hello.quit: %v\nstderr:\n%s", err, proc.stderr.String())
		}

		select {
		case <-proc.done:
			if proc.exitErr != nil {
				t.Fatalf("examples/hello exited with error after hello.quit: %v\nstderr:\n%s",
					proc.exitErr, proc.stderr.String())
			}
		case <-time.After(max(time.Until(quitDeadline), 0)):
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

		if sigErr := cmd.Process.Signal(os.Interrupt); sigErr != nil {
			_ = cmd.Process.Kill()
			<-done
			return
		}
		select {
		case <-done:
			if !isExpectedInterruptExit(exitErr) {
				t.Fatalf("examples/hello exited unexpectedly after SIGINT: %v\nstderr:\n%s",
					exitErr, stderr.String())
			}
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

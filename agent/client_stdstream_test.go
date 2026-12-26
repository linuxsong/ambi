//go:build !js

package agent_test

import (
	"errors"
	"io"
	"os"
	"testing"
	"time"

	"github.com/linuxsong/ambi/agent"
)

func mustPipe(t *testing.T) (*os.File, *os.File) {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = r.Close()
		_ = w.Close()
	})
	return r, w
}

func waitFileClosed(t *testing.T, name string, f *os.File, writer bool) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	var buf [1]byte
	for {
		var err error
		if writer {
			// A zero-byte write checks poll.FD closed state without filling the
			// unread pipe buffer or blocking.
			_, err = f.Write(nil)
		} else {
			_, err = f.Read(buf[:])
		}
		if errors.Is(err, os.ErrClosed) {
			return
		}
		if err != nil && (writer || !errors.Is(err, io.EOF)) {
			op := "Read"
			if writer {
				op = "Write"
			}
			t.Fatalf("%s.%s() = %v, want os.ErrClosed", name, op, err)
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s to close", name)
		}
		time.Sleep(time.Millisecond)
	}
}

// TestClientStdStreamSnapshot requires blocking OS pipes (os.Pipe), which
// js/wasm does not implement (ENOSYS). Cross-platform snapshot coverage runs in
// TestNewClientStdStreamSnapshot.
func TestClientStdStreamSnapshot(t *testing.T) {
	origStdin, origStdout := os.Stdin, os.Stdout
	restoreStd := func() {
		os.Stdin = origStdin
		os.Stdout = origStdout
	}

	t.Run("std streams at construction stay open after redirect", func(t *testing.T) {
		defer restoreStd()
		inR, inW := mustPipe(t)
		_, outW := mustPipe(t)
		otherInR, _ := mustPipe(t)
		_, otherOutW := mustPipe(t)

		os.Stdin = inR
		os.Stdout = outW
		c := agent.NewClient(inR, outW)

		os.Stdin = otherInR
		os.Stdout = otherOutW
		if err := inW.Close(); err != nil {
			t.Fatal(err)
		}
		if _, err := c.Windows(); err == nil {
			t.Fatal("Windows succeeded after stdin EOF")
		}
		if err := c.Close(); err != nil {
			t.Fatalf("Close: %v", err)
		}
		var buf [1]byte
		if _, err := inR.Read(buf[:]); err != nil && !errors.Is(err, io.EOF) {
			t.Fatalf("std reader unexpectedly closed: %v", err)
		}
		if _, err := outW.WriteString("ok"); err != nil {
			t.Fatalf("std writer write failed after Close: %v", err)
		}
	})

	t.Run("non-std pipes close even after globals redirect to them", func(t *testing.T) {
		defer restoreStd()
		inR, inW := mustPipe(t)
		_, outW := mustPipe(t)

		c := agent.NewClient(inR, outW)
		os.Stdin = inR
		os.Stdout = outW
		if err := inW.Close(); err != nil {
			t.Fatal(err)
		}
		waitFileClosed(t, "non-std reader", inR, false)
		waitFileClosed(t, "non-std writer", outW, true)
		if err := c.Close(); err != nil {
			t.Fatalf("Close: %v", err)
		}
	})
}

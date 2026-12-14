//go:build unix

package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// Run the bundler in a subprocess so signals exercise its real handler.
// The shim only replaces go build, making its lifetime observable.
func TestWindowsBundleSignal(t *testing.T) {
	if os.Getenv("AMBI_BUNDLE_SIGNAL_CHILD") == "1" {
		s := spec{Target: "windows/amd64", Exe: "demo", Version: "1", WGPU: "wgpu_native.dll", WebView2: "WebView2Loader.dll", Out: "dist"}
		if _, err := buildBundle(s, ".", "", t.TempDir()); err != nil {
			os.Exit(1)
		}
		return
	}
	s := windowsBuildFixture(t)
	realGo, err := exec.LookPath("go")
	if err != nil {
		t.Fatal(err)
	}
	shimDir := t.TempDir()
	shim := "#!/bin/sh\nif [ \"$1\" = build ]; then echo $$ > builder.pid; exec sleep 60; fi\nexec \"$AMBI_REAL_GO\" \"$@\"\n"
	if err := os.WriteFile(filepath.Join(shimDir, "go"), []byte(shim), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, sig := range []os.Signal{os.Interrupt, syscall.SIGTERM} {
		t.Run(sig.String(), func(t *testing.T) {
			cmd := exec.Command(os.Args[0], "-test.run=^TestWindowsBundleSignal$")
			cmd.Env = append(os.Environ(), "PATH="+shimDir+":"+os.Getenv("PATH"), "AMBI_REAL_GO="+realGo, "AMBI_BUNDLE_SIGNAL_CHILD=1")
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			done := make(chan error, 1)
			go func() { done <- cmd.Wait() }()
			t.Cleanup(func() { _ = cmd.Process.Kill() })
			var pid int
			deadline := time.Now().Add(10 * time.Second)
			for time.Now().Before(deadline) {
				select {
				case err := <-done:
					t.Fatalf("bundler exited before build started: %v", err)
				default:
				}
				buf, _ := os.ReadFile("builder.pid")
				if pid, _ = strconv.Atoi(strings.TrimSpace(string(buf))); pid > 0 {
					break
				}
				time.Sleep(10 * time.Millisecond)
			}
			if pid <= 0 {
				t.Fatal("go build did not start")
			}
			if _, err := buildBundle(s, ".", "", t.TempDir()); err == nil || !strings.Contains(err.Error(), "already exists") {
				t.Fatalf("concurrent build: %v", err)
			}
			if err := cmd.Process.Signal(sig); err != nil {
				t.Fatal(err)
			}
			select {
			case err := <-done:
				if err == nil {
					t.Fatal("interrupted bundler reported success")
				}
			case <-time.After(10 * time.Second):
				t.Fatal("bundler did not exit on signal")
			}
			if err := syscall.Kill(pid, 0); err != syscall.ESRCH {
				t.Errorf("go build process %d after signal: %v", pid, err)
			}
			if _, err := os.Stat(windowsObjectName); !os.IsNotExist(err) {
				t.Errorf("temporary object after signal: %v", err)
			}
			if err := os.Remove("builder.pid"); err != nil {
				t.Fatal(err)
			}
		})
	}
}

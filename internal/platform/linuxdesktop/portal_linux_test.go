//go:build linux && !android && (amd64 || arm64)

package linuxdesktop

import (
	"bufio"
	"os/exec"
	"testing"

	"github.com/linuxsong/ambi/internal/platform"
)

func startTestSessionBus(t *testing.T) func() error {
	t.Helper()
	bin, err := exec.LookPath("dbus-daemon")
	if err != nil {
		t.Skip("dbus-daemon unavailable")
	}
	cmd := exec.Command(bin, "--session", "--nofork", "--address=unix:tmpdir="+t.TempDir(), "--print-address=1")
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
	addr, err := bufio.NewReader(out).ReadString('\n')
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("DBUS_SESSION_BUS_ADDRESS", addr[:len(addr)-1])
	return cmd.Process.Kill
}

func TestPortalNilContextDoesNotPanic(t *testing.T) {
	startTestSessionBus(t)

	conn, err := openPortalSession(nil)
	if err != nil {
		t.Fatalf("openPortalSession(nil) error: %v", err)
	}
	defer conn.Close()

	if ver, ok := portalInterfaceVersion(nil, conn, fileChooserInterface); ok || ver != 0 {
		t.Fatalf("portalInterfaceVersion(nil) = (%d, %v), want (0, false) without portal owner", ver, ok)
	}
	if paths, handled, err := portalOpenFiles(nil, "", platform.OpenOptions{Title: "Open"}); handled || err != nil || len(paths) != 0 {
		t.Fatalf("portalOpenFiles(nil) = (%v, %v, %v), want (nil, false, nil)", paths, handled, err)
	}
	if path, handled, err := portalSaveFile(nil, "", platform.SaveOptions{Name: "file.txt"}); handled || err != nil || path != "" {
		t.Fatalf("portalSaveFile(nil) = (%q, %v, %v), want (\"\", false, nil)", path, handled, err)
	}
}

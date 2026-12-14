package e2e

import (
	"errors"
	"os"
	"runtime"
	"testing"
	"time"

	"github.com/linuxsong/ambi/agent"
	"github.com/linuxsong/ambi/internal/inputinject"
)

// injector opens system input injection (D1170) into a's window and maps
// the Agent tree's logical coordinates onto it. It skips the test where the
// platform cannot inject or the process may not.
func (a *app) injector(t *testing.T) *inputinject.Driver {
	t.Helper()
	d, err := inputinject.Open(a.cmd.Process.Pid, "", 10*time.Second)
	switch {
	case errors.Is(err, inputinject.ErrUnsupported), errors.Is(err, inputinject.ErrNotTrusted):
		t.Skip(err)
	case err != nil:
		t.Fatal(err)
	}
	t.Cleanup(d.Close)
	a.locate(t, d)
	return d
}

// locate maps d onto the window's current logical size.
func (a *app) locate(t *testing.T, d *inputinject.Driver) {
	t.Helper()
	root := a.observe(t).Tree
	if err := d.Locate(root.Bounds[2], root.Bounds[3]); err != nil {
		t.Fatal(err)
	}
}

func center(n *agent.Node) (float32, float32) {
	return n.Bounds[0] + n.Bounds[2]/2, n.Bounds[1] + n.Bounds[3]/2
}

// clickNode clicks the center of n with the left button.
func clickNode(t *testing.T, d *inputinject.Driver, n *agent.Node) {
	t.Helper()
	x, y := center(n)
	mustInject(t, d.Click(x, y, inputinject.ButtonLeft))
}

// mustInject fails the test on an injection error, or skips it where the
// platform cannot inject that kind of input.
func mustInject(t *testing.T, err error) {
	t.Helper()
	switch {
	case errors.Is(err, inputinject.ErrUnsupported):
		t.Skip(err)
	case err != nil:
		t.Fatal(err)
	}
}

// needCursor skips a test that hovers on macOS unless AMBI_INJECT_CURSOR=1:
// there Driver.Move warps the real cursor over the window (D1170), so such
// tests run only in a booked real-window slot, never in stage or check.sh.
func needCursor(t *testing.T) {
	t.Helper()
	if !cursorAllowed() {
		t.Skip("moves the real cursor (会移动真实光标); set AMBI_INJECT_CURSOR=1 in a booked real-window slot")
	}
}

// cursorAllowed reports whether a test may hover: everywhere but macOS, and
// there only with AMBI_INJECT_CURSOR=1 (needCursor).
func cursorAllowed() bool {
	return runtime.GOOS != "darwin" || os.Getenv("AMBI_INJECT_CURSOR") == "1"
}

//go:build darwin && arm64

package e2e

import (
	"bufio"
	"cmp"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/linuxsong/ambi/internal/inputinject"
)

// TestDispatchWaitAppKit injects the scrolling loads' touchpad gestures
// (scroller), after one warm-up pass it leaves out as driveLoad does, into a
// minimal AppKit view that uses no ambi package
// (internal/cmd/appkit-wait) and logs how long AppKit took from each
// event's timestamp to the view's scrollWheel:, for comparison with ambi's
// input_wait_ms (D1178 R4, D3522). It fails when the probe receives no
// events, when a mode other than idle draws no display link frame (the
// probe then exits non-zero, D3523) or when a Metal frame fails; the
// readings are for a person to compare. It moves the real cursor
// (needCursor).
//
// AMBI_DISPATCH_MODES lists the probe modes (default "idle link work";
// "metal" also presents frames), AMBI_DISPATCH_PASSES the down-and-up
// gesture pairs per mode (default 10) and AMBI_DISPATCH_OUT a directory to
// keep each mode's summary.txt and samples.csv in. AMBI_DISPATCH_TRACE=1
// also records each mode's run loop into runloop.trace there (D3523).
// AMBI_DISPATCH_COALESCE=off turns AppKit's event coalescing off in the
// probe (-coalesce=false, D3523).
func TestDispatchWaitAppKit(t *testing.T) {
	needCursor(t)
	var probeArgs []string
	switch c := os.Getenv("AMBI_DISPATCH_COALESCE"); c {
	case "", "on":
	case "off":
		probeArgs = append(probeArgs, "-coalesce=false")
	default:
		t.Fatalf("AMBI_DISPATCH_COALESCE=%q: want on or off", c)
	}
	bin := build(t, "internal/cmd/appkit-wait")
	passes := 10
	if s := os.Getenv("AMBI_DISPATCH_PASSES"); s != "" {
		n, err := strconv.Atoi(s)
		if err != nil || n < 1 {
			t.Fatalf("AMBI_DISPATCH_PASSES=%q: want a positive integer", s)
		}
		passes = n
	}
	out := cmp.Or(os.Getenv("AMBI_DISPATCH_OUT"), t.TempDir())
	for _, mode := range strings.Fields(cmp.Or(os.Getenv("AMBI_DISPATCH_MODES"), "idle link work")) {
		t.Run(mode, func(t *testing.T) {
			dispatchWait(t, bin, mode, passes, filepath.Join(out, mode), probeArgs)
		})
	}
}

func dispatchWait(t *testing.T, bin, mode string, passes int, dir string, probeArgs []string) {
	const (
		title         = "appkit-wait"
		width, height = 480, 360
	)
	args := []string{"-mode", mode, "-out", dir, "-title", title,
		"-width", strconv.Itoa(width), "-height", strconv.Itoa(height)}
	args = append(args, probeArgs...)
	if os.Getenv("AMBI_DISPATCH_TRACE") == "1" {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		args = append(args, "-trace", filepath.Join(dir, "runloop.trace"))
	}
	cmd := exec.Command(bin, args...)
	cmd.Stderr = os.Stderr
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	exited := false
	t.Cleanup(func() {
		if !exited {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
		}
	})
	lines := make(chan string, 64)
	go func() {
		defer close(lines)
		sc := bufio.NewScanner(stdout)
		for sc.Scan() {
			lines <- sc.Text()
		}
	}()
	select {
	case l, ok := <-lines:
		if !ok || l != "ready" {
			t.Fatalf("appkit-wait printed %q before ready", l)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("appkit-wait not ready after 10 s")
	}

	d, err := inputinject.Open(cmd.Process.Pid, title, 10*time.Second)
	switch {
	case errors.Is(err, inputinject.ErrUnsupported), errors.Is(err, inputinject.ErrNotTrusted):
		t.Skip(err)
	case err != nil:
		t.Fatal(err)
	}
	defer d.Close()
	if err := d.Locate(width, height); err != nil {
		t.Fatal(err)
	}
	s := scroller{d: d, x: width / 2, y: height / 2}
	mustInject(t, d.Move(s.x, s.y))
	// One warm-up pass that the probe drops, as driveLoad warms up.
	s.gesture(t, 1)
	s.gesture(t, -1)
	time.Sleep(200 * time.Millisecond)
	if _, err := io.WriteString(stdin, "measure\n"); err != nil {
		t.Fatal(err)
	}
	for range passes {
		s.gesture(t, 1)
		s.gesture(t, -1)
	}
	// Let the last events arrive before asking for the summary.
	time.Sleep(200 * time.Millisecond)
	_ = stdin.Close()

	var summary strings.Builder
	timeout := time.After(10 * time.Second)
	for done := false; !done; {
		select {
		case l, ok := <-lines:
			if !ok {
				done = true
				break
			}
			summary.WriteString(l + "\n")
		case <-timeout:
			t.Fatalf("appkit-wait printed no summary in 10 s; so far:\n%s", summary.String())
		}
	}
	exited = true
	if err := cmd.Wait(); err != nil {
		t.Fatalf("appkit-wait: %v\n%s", err, summary.String())
	}
	sent := 2 * passes * (gestureSteps + 2)
	t.Logf("sent %d events (%d gestures of %d changes, %v apart); kept in %s\n%s",
		sent, 2*passes, gestureSteps, gestureGap, dir, summary.String())
	if !strings.Contains(summary.String(), "appkit-wait: mode="+mode+" runs=1 events=") || strings.Contains(summary.String(), " events=0 ") {
		t.Fatalf("appkit-wait received no scroll events:\n%s", summary.String())
	}
	if strings.Contains(summary.String(), "Metal frame failed") {
		t.Errorf("appkit-wait could not present:\n%s", summary.String())
	}
	if slices.Contains(probeArgs, "-coalesce=false") && !strings.Contains(summary.String(), " coalescing=false") {
		t.Errorf("appkit-wait left event coalescing on:\n%s", summary.String())
	}
}

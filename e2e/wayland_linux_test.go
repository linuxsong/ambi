//go:build linux && !android && (amd64 || arm64) && ambi_wayland_test

package e2e

import (
	"context"
	"encoding/json"
	"fmt"
	"image"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/linuxsong/ambi/agent"
	"github.com/linuxsong/ambi/internal/platform/sni/snitest"
	"github.com/linuxsong/ambi/internal/testexcl"
)

// These tests require the pinned, private Weston started by wayland-test.sh.
// Map Mesa's FIFO objects and the application's one-shot callbacks to the
// titled wl_surface. Activity on a visible peer cannot qualify the target.
var (
	xdgSurface = regexp.MustCompile(`\.get_xdg_surface\(new id xdg_surface#(\d+), wl_surface#(\d+)\)`)
	topLevel   = regexp.MustCompile(`xdg_surface#(\d+)\.get_toplevel\(new id xdg_toplevel#(\d+)\)`)
	setTitle   = regexp.MustCompile(`xdg_toplevel#(\d+)\.set_title\("([^"]+)"\)`)
	getFIFO    = regexp.MustCompile(`\.get_fifo\(new id wp_fifo_v1#(\d+), wl_surface#(\d+)\)`)
	setBarrier = regexp.MustCompile(`wp_fifo_v1#(\d+)\.set_barrier\(\)`)
	frame      = regexp.MustCompile(`wl_surface#(\d+)\.frame\(new id wl_callback#(\d+)\)`)
	done       = regexp.MustCompile(`wl_callback#(\d+)\.done\(`)
)

type wireWindow struct {
	barriers, callbacks int
	outstanding         string
}

func windowTrace(log string) map[string]wireWindow {
	xs, tops, titles := map[string]string{}, map[string]string{}, map[string]string{}
	fifos, callbacks := map[string]string{}, map[string]string{}
	surfaces := map[string]wireWindow{}
	for line := range strings.Lines(log) {
		switch {
		case strings.Contains(line, ".get_xdg_surface("):
			if m := xdgSurface.FindStringSubmatch(line); m != nil {
				xs[m[1]] = m[2]
			}
		case strings.Contains(line, ".get_toplevel("):
			if m := topLevel.FindStringSubmatch(line); m != nil {
				tops[m[2]] = xs[m[1]]
			}
		case strings.Contains(line, ".set_title("):
			if m := setTitle.FindStringSubmatch(line); m != nil {
				titles[m[2]] = tops[m[1]]
			}
		case strings.Contains(line, ".get_fifo("):
			if m := getFIFO.FindStringSubmatch(line); m != nil {
				fifos[m[1]] = m[2]
			}
		case strings.Contains(line, ".set_barrier("):
			if m := setBarrier.FindStringSubmatch(line); m != nil {
				surface := fifos[m[1]]
				w := surfaces[surface]
				w.barriers++
				surfaces[surface] = w
			}
		case strings.Contains(line, ".frame(") && !strings.Contains(line, "{mesa "):
			if m := frame.FindStringSubmatch(line); m != nil {
				callbacks[m[2]] = m[1]
				w := surfaces[m[1]]
				w.outstanding = m[2]
				surfaces[m[1]] = w
			}
		case strings.Contains(line, "wl_callback#") && strings.Contains(line, ".done(") && !strings.Contains(line, "{mesa "):
			if m := done.FindStringSubmatch(line); m != nil {
				if surface, ok := callbacks[m[1]]; ok {
					w := surfaces[surface]
					w.callbacks++
					w.outstanding = ""
					surfaces[surface] = w
					delete(callbacks, m[1])
				}
			}
		}
	}
	result := map[string]wireWindow{}
	for title, surface := range titles {
		result[title] = surfaces[surface]
	}
	return result
}

const (
	targetTitle = "WSI target"
	peerTitle   = "WSI peer"
)

type fixture struct {
	*app
	trace        *lockedBuffer
	target, peer string
	value        int
}

func startWayland(t *testing.T) *fixture {
	t.Helper()
	if os.Getenv("AMBI_WINDOW_BACKEND") != "wayland" || os.Getenv("AMBI_GUI_TESTS") != "1" || os.Getenv("DISPLAY") != "" {
		t.Fatal("use scripts/linux/wayland-test.sh: strict Wayland, no X display and GUI tests enabled are required")
	}
	trace := &lockedBuffer{}
	cmd := exec.Command(build(t, "e2e/testdata/wayland"), "-defer-peer")
	cmd.Env = append(os.Environ(), "AMBI_AGENT=stdio", "WAYLAND_DEBUG=client")
	cmd.Stderr = trace
	f := &fixture{app: launch(t, cmd), trace: trace}
	t.Cleanup(func() {
		if t.Failed() {
			log := trace.String()
			if err := os.WriteFile(filepath.Join(t.ArtifactDir(), "wayland.log"), []byte(log), 0600); err != nil {
				t.Log(err)
			}
			if len(log) > 7000 {
				log = log[len(log)-7000:]
			}
			t.Logf("Last client messages:\n%s", log)
		}
	})
	f.hello(t)
	windows := f.windows(t)
	if len(windows) != 1 || windows[0].Title != targetTitle {
		t.Fatalf("expected the target window first, got %+v", windows)
	}
	f.target = windows[0].ID
	for end := time.Now().Add(15 * time.Second); ; time.Sleep(30 * time.Millisecond) {
		wire := windowTrace(trace.String())
		if wire[targetTitle].barriers > 0 && wire[targetTitle].callbacks > 0 {
			if f.peer == "" {
				// Weston stacks newly mapped toplevels on top. A maximize
				// request alone does not raise an already mapped window.
				f.command(t, "open-peer")
				for _, w := range f.windows(t) {
					if w.Title == peerTitle {
						f.peer = w.ID
					}
				}
				if f.peer == "" {
					t.Fatal("open-peer did not create a window")
				}
			} else if wire[peerTitle].barriers > 0 && wire[peerTitle].callbacks > 0 {
				return f
			}
		}
		if time.Now().After(end) {
			t.Fatalf("missing per-window Mesa FIFO barriers or wl_surface.frame callbacks: %+v", wire)
		}
	}
}

func (f *fixture) command(t *testing.T, action string) {
	t.Helper()
	arg, _ := json.Marshal(action)
	if _, err := f.c.Invoke(agent.InvokeParams{Window: f.target, Action: "fixture.control", Arg: arg}); err != nil {
		t.Fatal(err)
	}
}

// Capture compositor stacking order, bounds and opacity. A maximize request
// alone is insufficient evidence that the tested surface was really covered.
type sceneWindow struct {
	index  int
	rect   image.Rectangle
	opaque bool
}

var bounds = regexp.MustCompile(`position: \((-?\d+), (-?\d+)\) -> \((-?\d+), (-?\d+)\)`)

func scene(t *testing.T) map[string]sceneWindow {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "weston-debug", "scene-graph").Output()
	if err != nil {
		t.Fatalf("Weston scene-graph: %v", err)
	}
	result := map[string]sceneWindow{}
	title := ""
	for i, line := range strings.Split(string(out), "\n") {
		switch {
		case strings.HasPrefix(line, "\tView ") || strings.HasPrefix(line, "Layer "):
			title = ""
			for _, s := range []string{targetTitle, peerTitle} {
				if strings.Contains(line, "top-level window '"+s+"'") {
					title = s
					result[s] = sceneWindow{index: i}
				}
			}
		case title != "":
			w := result[title]
			if m := bounds.FindStringSubmatch(line); m != nil {
				var coords [4]int
				for j := range coords {
					coords[j], _ = strconv.Atoi(m[j+1])
				}
				w.rect = image.Rect(coords[0], coords[1], coords[2], coords[3])
			} else if strings.Contains(line, "[fully opaque]") {
				w.opaque = true
			}
			result[title] = w
		}
	}
	return result
}

func covered(s map[string]sceneWindow) bool {
	peer, target := s[peerTitle], s[targetTitle]
	return !target.rect.Empty() && target.rect.In(peer.rect) && peer.index < target.index && peer.opaque
}

func (f *fixture) observeWindow(t *testing.T, id string) agent.ObserveResult {
	t.Helper()
	obs, err := f.c.Observe(agent.ObserveParams{Window: id})
	if err != nil {
		t.Fatal(err)
	}
	return obs
}

// Every stage times a real Agent mutation, reads its committed semantics and
// checks the visible peer's UI animation and actual GPU submissions.
func (f *fixture) progress(t *testing.T, stage string, visibleTarget bool) {
	t.Helper()
	before := windowTrace(f.trace.String())
	tick := f.observeWindow(t, f.peer).Tree.Find("fixture/tick")
	start := time.Now()
	f.command(t, "increment")
	f.value++
	elapsed := time.Since(start)
	if elapsed > 2*time.Second {
		t.Fatalf("%s: Agent mutation took %s", stage, elapsed)
	}
	value := f.observeWindow(t, f.target).Tree.Find("fixture/value")
	if value == nil || value.Label != strconv.Itoa(f.value) {
		t.Fatalf("%s: missing revision with value %d", stage, f.value)
	}
	time.Sleep(450 * time.Millisecond)
	after := windowTrace(f.trace.String())
	peerTick := f.observeWindow(t, f.peer).Tree.Find("fixture/tick")
	if tick == nil || peerTick == nil || tick.Label == peerTick.Label || after[peerTitle].barriers <= before[peerTitle].barriers {
		t.Fatalf("%s: peer animation or GPU submissions stopped, before=%+v after=%+v", stage, before[peerTitle], after[peerTitle])
	}
	b, a := before[targetTitle], after[targetTitle]
	stalled := b.outstanding != "" && b.outstanding == a.outstanding && b.callbacks == a.callbacks
	barriers := a.barriers - b.barriers
	if visibleTarget && (barriers == 0 || a.callbacks == b.callbacks) {
		t.Fatalf("%s: visible target failed to present, before=%+v after=%+v", stage, b, a)
	}
	t.Logf("%s: Agent=%s, target FIFO barriers=%d, frame callbacks=%d, same callback outstanding for >=450ms=%t, peer barriers=%d",
		stage, elapsed, barriers, a.callbacks-b.callbacks, stalled, after[peerTitle].barriers-before[peerTitle].barriers)
	if !visibleTarget && barriers == 0 && !stalled {
		t.Fatalf("%s: no FIFO barrier or stalled callback was observed on the target", stage)
	}
	if !visibleTarget && stalled {
		// The same callback has already missed the compositor deadline. Now
		// time new work on the UI loop without including stall detection.
		start := time.Now()
		f.command(t, "increment")
		f.value++
		value := f.observeWindow(t, f.target).Tree.Find("fixture/value")
		if value == nil || value.Label != strconv.Itoa(f.value) {
			t.Fatalf("%s: Agent mutation did not reach the stalled window's semantics", stage)
		}
		for {
			next := f.observeWindow(t, f.peer).Tree.Find("fixture/tick")
			elapsed := time.Since(start)
			if elapsed > 250*time.Millisecond {
				t.Fatalf("%s: UI, Agent and peer failed to progress within 250 ms (%s)", stage, elapsed)
			}
			if next != nil && next.Label != peerTick.Label {
				t.Logf("%s: UI mutation, Agent observation and peer animation advanced in %s after callback timeout", stage, elapsed)
				break
			}
			time.Sleep(time.Millisecond)
		}
		if last := windowTrace(f.trace.String())[targetTitle]; last != a {
			t.Fatalf("%s: stalled target presented or received a callback during logical progress: before=%+v after=%+v", stage, a, last)
		}
	}
}

func TestWaylandOutputScale(t *testing.T) {
	testexcl.Exclusive(t)
	f := startWayland(t)
	obs := f.observeWindow(t, f.target)
	var width, height int
	size := obs.Tree.Find("fixture/size")
	if size == nil {
		t.Fatal("logical size missing")
	}
	if _, err := fmt.Sscanf(size.Label, "%dx%d", &width, &height); err != nil {
		t.Fatal(err)
	}
	shot, err := f.c.Screenshot(agent.ScreenshotParams{Window: f.target})
	if err != nil {
		t.Fatal(err)
	}
	// WindowSize is the client content. Weston also sees the framework's
	// Standard title bar in the full logical surface.
	bounds := scene(t)[targetTitle].rect
	if width < 1 || height < 1 || bounds.Dx() != width || bounds.Dy() < height ||
		shot.Width != 2*bounds.Dx() || shot.Height != 2*bounds.Dy() {
		t.Fatalf("scale=2: content %dx%d, Weston bounds %v, physical screenshot %dx%d", width, height, bounds, shot.Width, shot.Height)
	}
	if !strings.Contains(f.trace.String(), ".set_buffer_scale(2)") {
		t.Fatal("missing actual wl_surface.set_buffer_scale(2)")
	}
	f.progress(t, "integer output scale 2", true)
}

func TestWaylandBackpressure(t *testing.T) {
	testexcl.Exclusive(t)
	f := startWayland(t)
	// A wedged WSI call must not hang the test runner on a synchronous RPC.
	watchdog := time.AfterFunc(20*time.Second, func() { f.cmd.Process.Kill() })
	defer watchdog.Stop()
	f.progress(t, "multi-window", true)
	f.command(t, "cover")
	until := time.Now().Add(2 * time.Second)
	s := scene(t)
	for !covered(s) && time.Now().Before(until) {
		time.Sleep(50 * time.Millisecond)
		s = scene(t)
	}
	if !covered(s) {
		t.Fatalf("Weston did not fully cover the target with the opaque peer: %+v", s)
	}
	f.progress(t, "fully occluded", false)
	f.command(t, "uncover")
	s = scene(t)
	for end := time.Now().Add(3 * time.Second); covered(s) && time.Now().Before(end); {
		time.Sleep(50 * time.Millisecond)
		s = scene(t)
	}
	if covered(s) {
		t.Fatalf("target still covered after restore: %+v", s)
	}
	f.progress(t, "recovery after full occlusion", true)
	f.command(t, "minimize")
	for end := time.Now().Add(2 * time.Second); ; time.Sleep(50 * time.Millisecond) {
		s = scene(t)
		if _, present := s[targetTitle]; !present {
			f.progress(t, "minimized", false)
			break
		}
		if time.Now().After(end) {
			t.Fatalf("minimize did not remove the target from the Weston scene: %+v", s)
		}
	}
}

func TestWaylandDesktopServices(t *testing.T) {
	watcher, err := snitest.Start()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { watcher.Close() })
	if err := watcher.SetHost(true); err != nil {
		t.Fatal(err)
	}
	lifecycle, _, _ := startLifecycle(t)
	if name, ok := watcher.Registered(3 * time.Second); !ok || name == "" {
		t.Fatal("the Wayland lifecycle application's tray did not register on the session bus")
	}
	t.Logf("registered status item: %s", lifecycle.label(t, "fixture/tray"))

	// Observe the actual chooser as an xdg_toplevel, then quit via the normal
	// Linux lifecycle so the application closes its open chooser.
	t.Setenv("GSK_RENDERER", "cairo")
	f := startWayland(t)
	f.command(t, "choose")
	for end := time.Now().Add(10 * time.Second); ; time.Sleep(100 * time.Millisecond) {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		out, err := exec.CommandContext(ctx, "weston-debug", "scene-graph").Output()
		cancel()
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(out), "top-level window 'Ambi chooser test' of zenity") {
			break
		}
		if time.Now().After(end) {
			t.Fatal("OpenFiles did not map the Wayland zenity file chooser")
		}
	}
	if err := f.cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	// Use app.wait so launch's single cmd.Wait goroutine owns Process.Wait and pipe teardown.
	err, exited := f.wait(15 * time.Second)
	if !exited {
		t.Fatal("wayland application did not exit after SIGTERM")
	}
	if err != nil {
		t.Fatal(err)
	}
}

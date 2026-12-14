//go:build linux && !android && (amd64 || arm64) && ambi_wayland_test

package e2e

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/linuxsong/ambi/agent"
	"github.com/linuxsong/ambi/internal/platform/sni/snitest"
)

var (
	tpXdgSurface   = regexp.MustCompile(`\.get_xdg_surface\(new id xdg_surface#(\d+), wl_surface#(\d+)\)`)
	tpToplevel     = regexp.MustCompile(`xdg_surface#(\d+)\.get_toplevel\(new id xdg_toplevel#(\d+)\)`)
	tpSetTitle     = regexp.MustCompile(`xdg_toplevel#(\d+)\.set_title\("([^"]+)"\)`)
	tpConfigure    = regexp.MustCompile(`xdg_surface#(\d+)\.configure\(`)
	tpAckConfigure = regexp.MustCompile(`xdg_surface#(\d+)\.ack_configure\(`)
	tpAttach       = regexp.MustCompile(`wl_surface#(\d+)\.attach\(([^,]+),`)
	tpGetFIFO      = regexp.MustCompile(`\.get_fifo\(new id wp_fifo_v1#(\d+), wl_surface#(\d+)\)`)
	tpSetBarrier   = regexp.MustCompile(`wp_fifo_v1#(\d+)\.set_barrier\(\)`)
	tpFrame        = regexp.MustCompile(`wl_surface#(\d+)\.frame\(new id wl_callback#(\d+)\)`)
	tpCallbackDone = regexp.MustCompile(`wl_callback#(\d+)\.done\(`)
)

type trayPanelWire struct {
	surface       string
	xdgSurfaces   int
	configures    int
	acks          int
	nonNullAttach int
	nilAttach     int
	barriers      int
	frameRequests int
	frameDones    int
}

func parseTrayPanelWire(log string) trayPanelWire {
	xsToSurf := map[string]string{}
	topToXS := map[string]string{}
	fifos := map[string]string{}
	callbacks := map[string]string{}

	var panelSurf string
	xdgSurfaces := map[string]int{}
	configures := map[string]int{}
	acks := map[string]int{}
	nonNullAttach := map[string]int{}
	nilAttach := map[string]int{}
	barriers := map[string]int{}
	frameReqs := map[string]int{}
	frameDones := map[string]int{}

	for line := range strings.Lines(log) {
		switch {
		case strings.Contains(line, ".get_xdg_surface("):
			if m := tpXdgSurface.FindStringSubmatch(line); m != nil {
				xsToSurf[m[1]] = m[2]
				xdgSurfaces[m[2]]++
			}
		case strings.Contains(line, ".get_toplevel("):
			if m := tpToplevel.FindStringSubmatch(line); m != nil {
				topToXS[m[2]] = m[1]
			}
		case strings.Contains(line, ".set_title("):
			if m := tpSetTitle.FindStringSubmatch(line); m != nil && m[2] == "ambi tray panel" {
				if xs := topToXS[m[1]]; xs != "" {
					panelSurf = xsToSurf[xs]
				}
			}
		case strings.Contains(line, ".configure(") && strings.Contains(line, "xdg_surface#"):
			if m := tpConfigure.FindStringSubmatch(line); m != nil {
				if surf := xsToSurf[m[1]]; surf != "" {
					configures[surf]++
				}
			}
		case strings.Contains(line, ".ack_configure("):
			if m := tpAckConfigure.FindStringSubmatch(line); m != nil {
				if surf := xsToSurf[m[1]]; surf != "" {
					acks[surf]++
				}
			}
		case strings.Contains(line, ".attach(") && strings.Contains(line, "wl_surface#"):
			if m := tpAttach.FindStringSubmatch(line); m != nil {
				arg := strings.TrimSpace(m[2])
				if arg == "nil" {
					nilAttach[m[1]]++
				} else {
					nonNullAttach[m[1]]++
				}
			}
		case strings.Contains(line, ".get_fifo("):
			if m := tpGetFIFO.FindStringSubmatch(line); m != nil {
				fifos[m[1]] = m[2]
			}
		case strings.Contains(line, ".set_barrier("):
			if m := tpSetBarrier.FindStringSubmatch(line); m != nil {
				if surf := fifos[m[1]]; surf != "" {
					barriers[surf]++
				}
			}
		case strings.Contains(line, ".frame(") && !strings.Contains(line, "{mesa "):
			if m := tpFrame.FindStringSubmatch(line); m != nil {
				callbacks[m[2]] = m[1]
				frameReqs[m[1]]++
			}
		case strings.Contains(line, "wl_callback#") && strings.Contains(line, ".done(") && !strings.Contains(line, "{mesa "):
			if m := tpCallbackDone.FindStringSubmatch(line); m != nil {
				if surf := callbacks[m[1]]; surf != "" {
					frameDones[surf]++
					delete(callbacks, m[1])
				}
			}
		}
	}

	if panelSurf == "" {
		return trayPanelWire{}
	}
	return trayPanelWire{
		surface:       panelSurf,
		xdgSurfaces:   xdgSurfaces[panelSurf],
		configures:    configures[panelSurf],
		acks:          acks[panelSurf],
		nonNullAttach: nonNullAttach[panelSurf],
		nilAttach:     nilAttach[panelSurf],
		barriers:      barriers[panelSurf],
		frameRequests: frameReqs[panelSurf],
		frameDones:    frameDones[panelSurf],
	}
}

func westonSceneHasTrayPanel(t *testing.T) (bool, string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "weston-debug", "scene-graph").Output()
	if err != nil {
		t.Fatalf("weston-debug scene-graph: %v", err)
	}
	s := string(out)
	return strings.Contains(s, "top-level window 'ambi tray panel'"), s
}

func awaitCondition(timeout time.Duration, cond func() bool) bool {
	deadline := time.Now().Add(timeout)
	for {
		if cond() {
			return true
		}
		if time.Now().After(deadline) {
			return false
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestWaylandTrayPanelReopen(t *testing.T) {
	if os.Getenv("AMBI_WINDOW_BACKEND") != "wayland" || os.Getenv("AMBI_GUI_TESTS") != "1" || os.Getenv("DISPLAY") != "" {
		t.Fatal("requires strict Wayland environment with AMBI_GUI_TESTS=1 and empty DISPLAY")
	}
	watcher, err := snitest.Start()
	if err != nil {
		t.Fatalf("snitest.Start: %v", err)
	}
	t.Cleanup(func() { watcher.Close() })
	if err := watcher.SetHost(true); err != nil {
		t.Fatalf("watcher.SetHost(true): %v", err)
	}

	bin := build(t, "e2e/testdata/traypanel")
	for _, tc := range []struct {
		name         string
		withCallback bool
	}{
		{"StaticNoCallback", false},
		{"WithOnOpenChange", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			trace := &lockedBuffer{}
			var args []string
			if tc.withCallback {
				args = append(args, "-with-on-open-change")
			}
			cmd := exec.Command(bin, args...)
			cmd.Env = append(os.Environ(), "AMBI_AGENT=stdio", "WAYLAND_DEBUG=client")
			cmd.Stderr = trace
			a := launch(t, cmd)
			t.Cleanup(func() {
				if t.Failed() {
					log := trace.String()
					_ = os.WriteFile(filepath.Join(t.ArtifactDir(), tc.name+"-wayland.log"), []byte(log), 0o600)
					if len(log) > 8000 {
						log = log[len(log)-8000:]
					}
					t.Logf("Last client messages:\n%s", log)
				}
			})

			res, err := a.c.Hello(agent.HelloParams{Client: "e2e-traypanel", Capabilities: []string{agent.CapMutate}})
			if err != nil {
				t.Fatalf("Hello: %v", err)
			}
			if len(res.Windows) != 0 {
				t.Fatalf("expected 0 normal windows before panel opens, got %+v", res.Windows)
			}

			itemName, ok := watcher.Registered(10 * time.Second)
			if !ok {
				t.Fatal("SNI tray item did not register")
			}

			activate := func() {
				if err := watcher.Conn().Object(itemName, "/StatusNotifierItem").Call("org.kde.StatusNotifierItem.Activate", 0, int32(300), int32(20)).Err; err != nil {
					t.Fatalf("SNI Activate: %v", err)
				}
			}

			// 1. Initial open: expect configure, ack, non-null attach/present, frame done, and Weston scene-graph entry.
			activate()
			var w1 trayPanelWire
			if !awaitCondition(5*time.Second, func() bool {
				w1 = parseTrayPanelWire(trace.String())
				if w1.surface == "" || w1.configures < 1 || w1.acks < 1 || w1.nonNullAttach < 1 || w1.frameDones < 1 {
					return false
				}
				present, _ := westonSceneHasTrayPanel(t)
				return present
			}) {
				present, sg := westonSceneHasTrayPanel(t)
				t.Fatalf("initial open failed to present: wire=%+v sceneHasPanel=%v\nscene-graph:\n%s", w1, present, sg)
			}
			t.Logf("initial open: %+v", w1)

			// 2. Hide and reopen 5 cycles, recording real configure/ack and second presentation latency.
			latencies := make([]time.Duration, 0, 5)
			for round := range 5 {
				beforeHide := parseTrayPanelWire(trace.String())
				activate()
				if !awaitCondition(5*time.Second, func() bool {
					cur := parseTrayPanelWire(trace.String())
					if cur.nilAttach <= beforeHide.nilAttach {
						return false
					}
					present, _ := westonSceneHasTrayPanel(t)
					return !present
				}) {
					cur := parseTrayPanelWire(trace.String())
					present, sg := westonSceneHasTrayPanel(t)
					t.Fatalf("round %d hide failed: before=%+v cur=%+v sceneHasPanel=%v\nscene-graph:\n%s",
						round, beforeHide, cur, present, sg)
				}

				beforeReopen := parseTrayPanelWire(trace.String())
				reopenStart := time.Now()
				activate()
				var afterReopen trayPanelWire
				presented := awaitCondition(5*time.Second, func() bool {
					afterReopen = parseTrayPanelWire(trace.String())
					if afterReopen.xdgSurfaces <= beforeReopen.xdgSurfaces ||
						afterReopen.configures <= beforeReopen.configures ||
						afterReopen.acks <= beforeReopen.acks ||
						afterReopen.nonNullAttach <= beforeReopen.nonNullAttach ||
						afterReopen.frameDones <= beforeReopen.frameDones {
						return false
					}
					present, _ := westonSceneHasTrayPanel(t)
					return present
				})
				elapsed := time.Since(reopenStart)
				if !presented {
					present, sg := westonSceneHasTrayPanel(t)
					t.Fatalf("round %d reopen failed to present within 5s: before=%+v after=%+v delta(xdg=%d cfg=%d ack=%d attach=%d barrier=%d frameDone=%d) sceneHasPanel=%v\nscene-graph:\n%s",
						round, beforeReopen, afterReopen,
						afterReopen.xdgSurfaces-beforeReopen.xdgSurfaces,
						afterReopen.configures-beforeReopen.configures,
						afterReopen.acks-beforeReopen.acks,
						afterReopen.nonNullAttach-beforeReopen.nonNullAttach,
						afterReopen.barriers-beforeReopen.barriers,
						afterReopen.frameDones-beforeReopen.frameDones,
						present, sg)
				}
				latencies = append(latencies, elapsed)
				t.Logf("round %d reopen presented in %v: delta(xdg=%d cfg=%d ack=%d attach=%d barrier=%d frameDone=%d)",
					round, elapsed,
					afterReopen.xdgSurfaces-beforeReopen.xdgSurfaces,
					afterReopen.configures-beforeReopen.configures,
					afterReopen.acks-beforeReopen.acks,
					afterReopen.nonNullAttach-beforeReopen.nonNullAttach,
					afterReopen.barriers-beforeReopen.barriers,
					afterReopen.frameDones-beforeReopen.frameDones)
			}

			sorted := slices.Clone(latencies)
			sort.Slice(sorted, func(i, j int) bool { return sorted[i] < sorted[j] })
			t.Logf("%s real Weston tray panel reopen latency (n=5): P50=%v Max=%v samples=%v",
				tc.name, sorted[len(sorted)/2], sorted[len(sorted)-1], latencies)

			_, _ = a.c.Invoke(agent.InvokeParams{Action: "traypanel.quit"})
		})
	}
}

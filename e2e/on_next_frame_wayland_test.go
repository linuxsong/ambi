//go:build linux && !android && (amd64 || arm64) && ambi_wayland_test

package e2e

import (
	"os"
	"regexp"
	"strings"
	"testing"
)

var (
	onfXdgSurface = regexp.MustCompile(`\.get_xdg_surface\(new id xdg_surface#(\d+), wl_surface#(\d+)\)`)
	onfTopLevel   = regexp.MustCompile(`xdg_surface#(\d+)\.get_toplevel\(new id xdg_toplevel#(\d+)\)`)
	onfSetTitle   = regexp.MustCompile(`xdg_toplevel#(\d+)\.set_title\("([^"]+)"\)`)
	onfFrameReq   = regexp.MustCompile(`wl_surface#(\d+)\.frame\(new id wl_callback#(\d+)\)`)
	onfCommit     = regexp.MustCompile(`wl_surface#(\d+)\.commit\(\)`)
)

type onNextFrameNoCommitWire struct {
	targetSurface string
	sawNoCommit   bool
	frameReqs     int
	commits       int
}

func parseOnNextFrameNoCommitWire(log string) onNextFrameNoCommitWire {
	xsToSurf := map[string]string{}
	topToXS := map[string]string{}
	var targetSurf string
	inWindow := false
	sawBegin := false
	sawEnd := false
	frameReqs := 0
	commits := 0

	for line := range strings.Lines(log) {
		switch {
		case strings.Contains(line, "AMBI_ON_NEXT_FRAME_NOCOMMIT_BEGIN"):
			inWindow = true
			sawBegin = true
		case strings.Contains(line, "AMBI_ON_NEXT_FRAME_NOCOMMIT_END"):
			inWindow = false
			sawEnd = true
		case strings.Contains(line, ".get_xdg_surface("):
			if m := onfXdgSurface.FindStringSubmatch(line); m != nil {
				xsToSurf[m[1]] = m[2]
			}
		case strings.Contains(line, ".get_toplevel("):
			if m := onfTopLevel.FindStringSubmatch(line); m != nil {
				topToXS[m[2]] = m[1]
			}
		case strings.Contains(line, ".set_title("):
			if m := onfSetTitle.FindStringSubmatch(line); m != nil && m[2] == "ADR-112 OnNextFrame" {
				if xs := topToXS[m[1]]; xs != "" {
					targetSurf = xsToSurf[xs]
				}
			}
		}
		if !inWindow || targetSurf == "" {
			continue
		}
		if strings.Contains(line, ".frame(") {
			if m := onfFrameReq.FindStringSubmatch(line); m != nil && m[1] == targetSurf {
				frameReqs++
			}
		}
		if strings.Contains(line, ".commit(") {
			if m := onfCommit.FindStringSubmatch(line); m != nil && m[1] == targetSurf {
				commits++
			}
		}
	}

	return onNextFrameNoCommitWire{
		targetSurface: targetSurf,
		sawNoCommit:   sawBegin && sawEnd,
		frameReqs:     frameReqs,
		commits:       commits,
	}
}

func TestWaylandOnNextFrameInWindow(t *testing.T) {
	if os.Getenv("AMBI_GUI_TESTS") != "1" {
		t.Skip("set AMBI_GUI_TESTS=1 to open real windows")
	}
	bin := buildMetrics(t, "e2e/testdata/on_next_frame")
	strict := os.Getenv("AMBI_E2E_STRICT_IDLE") == "1"

	env := []string{"AMBI_WINDOW_BACKEND=wayland", "WAYLAND_DEBUG=client"}
	args := []string{"-executor=inline", "-nocommit-duration=300ms", "-idle-duration=400ms"}

	rep, code, stderr := runOnNextFrameProbe(t, bin, env, args...)
	if code == 2 && rep.Attention {
		t.Logf("rerunning Wayland probe once after external attention (%s): %s", rep.Stage, rep.Error)
		rep, code, stderr = runOnNextFrameProbe(t, bin, env, args...)
	}
	if code == 2 {
		if strict {
			t.Fatalf("attention (AMBI_E2E_STRICT_IDLE=1) stage=%s: %s\nstderr:\n%s", rep.Stage, rep.Error, stderr)
		}
		t.Skipf("attention at stage=%s: %s", rep.Stage, rep.Error)
	}
	if code != 0 {
		t.Fatalf("Wayland on_next_frame exited %d at stage=%s: %s\nstderr:\n%s", code, rep.Stage, rep.Error, stderr)
	}

	assertOnNextFrameCoreReport(t, rep)

	wire := parseOnNextFrameNoCommitWire(stderr)
	if wire.targetSurface == "" {
		t.Fatalf("did not observe Wayland xdg_toplevel.set_title for target window in WAYLAND_DEBUG log")
	}
	if !wire.sawNoCommit {
		t.Fatalf("missing BEGIN/END markers around no-commit interval in stderr")
	}
	if wire.commits != 0 || wire.frameReqs != 0 {
		t.Fatalf("no-commit OnNextFrame loop issued Wayland wire activity on wl_surface#%s: commits=%d frameReqs=%d",
			wire.targetSurface, wire.commits, wire.frameReqs)
	}
	if err := validateWaylandNoCommitReport(rep); err != nil {
		t.Fatal(err)
	}
}

//go:build darwin && !ios && arm64

package darwin

import (
	"context"
	"errors"
	"fmt"
	"image"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/linuxsong/ambi/internal/gpu"
	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/scene"
)

func probeProcessTable(t *testing.T) (rss int, web map[int]int) {
	t.Helper()
	out, err := exec.Command("/bin/ps", "-axo", "pid=,rss=,comm=").Output()
	if err != nil {
		t.Fatal(err)
	}
	web = map[int]int{}
	for _, row := range strings.Split(string(out), "\n") {
		f := strings.Fields(row)
		if len(f) < 3 {
			continue
		}
		pid, _ := strconv.Atoi(f[0])
		kib, _ := strconv.Atoi(f[1])
		if pid == os.Getpid() {
			rss = kib
		}
		if strings.HasPrefix(filepath.Base(f[len(f)-1]), "com.apple.WebKit.WebContent") {
			web[pid] = kib
		}
	}
	return
}

func probeProcessTool(path string, timeout time.Duration, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, path, args...)
	// Stack logging is for the target, not the diagnostic child process.
	cmd.Env = slices.DeleteFunc(os.Environ(), func(e string) bool {
		return strings.HasPrefix(e, "MallocStackLogging")
	})
	out, err := cmd.CombinedOutput()
	if ctx.Err() != nil {
		err = ctx.Err()
	}
	return strings.TrimSpace(string(out)), err
}

var probeFootprint = regexp.MustCompile(`Footprint:\s*([0-9]+)`)

type enduranceSample struct {
	minutes, footprintMiB float64
}

// footprintSlope fits the samples at and after the specified warmup.
func footprintSlope(samples []enduranceSample, warmup float64) float64 {
	var n, x, y, xx, xy float64
	for _, s := range samples {
		if s.minutes >= warmup {
			n++
			x += s.minutes
			y += s.footprintMiB
			xx += s.minutes * s.minutes
			xy += s.minutes * s.footprintMiB
		}
	}
	return (n*xy - x*y) / (n*xx - x*x)
}

func enduranceReport(t *testing.T, name, output string) {
	t.Helper()
	if dir := os.Getenv("AMBI_WEBVIEW_ENDURANCE_REPORT_DIR"); dir != "" {
		if err := os.WriteFile(filepath.Join(dir, filepath.Base(t.Name())+"-"+name+".txt"), []byte(output+"\n"), 0600); err != nil {
			t.Error(err)
		}
	} else if name != "leaks" {
		t.Logf("%s:\n%s", name, output)
	}
}

func TestWebViewEnduranceProbe(t *testing.T) {
	requireVisibleGUI(t)
	if os.Getenv("AMBI_WEBVIEW_ENDURANCE") != "1" {
		t.Skip("set AMBI_WEBVIEW_ENDURANCE=1 for the 30 minute groups")
	}
	t.Run("visible", func(t *testing.T) { webViewEndurance(t, true) })
	t.Run("occluded", func(t *testing.T) { webViewEndurance(t, false) })
}

func webViewEndurance(t *testing.T, visible bool) {
	_, baseline := probeProcessTable(t)
	p := openProbeWindow(t, 0, 300, 220)
	page := filepath.Join(t.TempDir(), "endurance.html")
	if err := os.WriteFile(page, []byte(`<!doctype html><body style="background:#169747"><script>
	window.ambi.onMessage = m => window.ambi.postMessage("echo:" + m);
	</script>`), 0600); err != nil {
		t.Fatal(err)
	}
	address := (&url.URL{Scheme: "file", Path: page}).String()
	isVisible := func() bool {
		return uint64(send(p.w.nsWindow, "occlusionState"))&occlusionVisible != 0
	}
	ownPIDs := map[int]bool{}
	missedPIDs := 0
	recordWebPID := func(h *webHost) {
		// The probe page has one frame. Use its WebContent PID to keep
		// other applications' processes out of our baseline diff.
		const method = "_webProcessIdentifier"
		if sendBool(h.view, "respondsToSelector:", sel(method)) {
			if pid := int(int32(send(h.view, method))); pid > 0 {
				ownPIDs[pid] = true
				return
			}
		}
		missedPIDs++
	}
	onMain(t, func() {
		r := msgRect(send(p.w.nsWindow, "screen"), sel("visibleFrame"))
		send(p.w.nsWindow, "setFrameOrigin:", nsPoint{X: r.Origin.X + r.Size.W - 325, Y: r.Origin.Y + 70})
		p.w.SetTitle("WebView endurance: " + filepath.Base(t.Name()))
		recordWebPID(p.w.webHosts[p.spec.ID])
		p.w.SyncHosts(nil)
		p.rec.allow = func(u string) bool { return u == address }
		p.spec.Rect = platform.Rect{X: 10, Y: 10, W: 270, H: 180}
		p.spec.Clip = p.spec.Rect
		if visible {
			const floatingWindowLevel = 3 // NSFloatingWindowLevel
			send(p.w.nsWindow, "setLevel:", int64(floatingWindowLevel))
			p.w.Activate()
		} else {
			send(p.w.nsWindow, "orderOut:", p.w.nsWindow)
		}
	})
	waitFor(t, "requested window visibility", 5*time.Second, func() bool {
		var matches bool
		onMain(t, func() { matches = isVisible() == visible })
		return matches
	})

	const duration, interval = 30 * time.Minute, time.Minute
	const warmup = 10 * time.Minute
	t.Logf("pid=%d visible=%v MallocStackLogging=%q", os.Getpid(), visible, os.Getenv("MallocStackLogging"))
	pid := strconv.Itoa(os.Getpid())
	var samples []enduranceSample
	var imageBytes, peakImageBytes, snapshotBytes uint64
	var hosts, clips, delegates, cycles, rendered, skipped, occluded, wrongVisibility int
	allNew := map[int]bool{}
	start := time.Now()
	deadline, nextSample := start.Add(duration), start

	observe := func() []int {
		elapsed := time.Since(start)
		rss, current := probeProcessTable(t)
		var stats gpu.Stats
		onMain(t, func() {
			stats = p.ctx.Stats()
			hosts, clips, delegates = len(p.w.webHosts), len(webClips), len(webDelegates)
		})
		imageBytes = stats.ImageCacheBytes
		var newPIDs, unattributedPIDs []int
		webRSS := 0
		for id, kib := range current {
			if _, seen := baseline[id]; seen {
				continue
			}
			if !ownPIDs[id] {
				unattributedPIDs = append(unattributedPIDs, id)
				continue
			}
			newPIDs = append(newPIDs, id)
			allNew[id] = true
			webRSS += kib
		}
		slices.Sort(newPIDs)
		slices.Sort(unattributedPIDs)
		output, err := probeProcessTool("/usr/bin/footprint", 10*time.Second, "--noCategories", "--format", "bytes", pid)
		m := probeFootprint.FindStringSubmatch(output)
		if err != nil || m == nil {
			t.Fatalf("footprint: %v: %s", err, output)
		}
		bytes, err := strconv.ParseUint(m[1], 10, 64)
		if err != nil {
			t.Fatal(err)
		}
		samples = append(samples, enduranceSample{minutes: elapsed.Minutes(), footprintMiB: float64(bytes) / (1 << 20)})
		t.Logf("elapsed=%s cycles=%d attempts=%d rendered=%d skipped=%d occluded=%d wrong_visibility=%d rss_kib=%d footprint_bytes=%d images=%d image_bytes=%d peak_image_bytes=%d image_uploads=%d hosts=%d clips=%d delegates=%d new_web_pids=%v new_web_rss_kib=%d unattributed_web_pids=%v",
			elapsed.Round(time.Second), cycles, rendered+skipped+occluded, rendered, skipped, occluded, wrongVisibility, rss, bytes, stats.ImagesCached, imageBytes, peakImageBytes, stats.ImageUploads, hosts, clips, delegates, newPIDs, webRSS, unattributedPIDs)
		return newPIDs
	}
	summarize := func(label string) {
		output, err := probeProcessTool("/usr/bin/vmmap", 30*time.Second, "-summary", pid)
		enduranceReport(t, "vmmap-"+label, output)
		if err != nil {
			t.Logf("vmmap %s: %v", label, err)
			output, err = probeProcessTool("/usr/bin/footprint", 30*time.Second, "--format", "bytes", pid)
			enduranceReport(t, "footprint-"+label, output)
			if err != nil {
				t.Logf("footprint %s: %v", label, err)
			}
		}
	}
	awaitEvent := func(name string, check func(platform.WebViewEvent) bool) {
		waitFor(t, name, 5*time.Second, func() bool {
			var found bool
			onMain(t, func() { found = slices.ContainsFunc(p.rec.events, check) })
			return found
		})
	}

	var sc scene.Scene
	vmmapTaken := false
	for time.Now().Before(deadline) {
		if !time.Now().Before(nextSample) {
			observe()
			nextSample = nextSample.Add(interval)
		}
		if !vmmapTaken && time.Since(start) >= warmup {
			summarize("warmup")
			vmmapTaken = true
		}
		live := p.spec
		live.Config = platform.WebViewConfig{Script: fmt.Sprintf("window.cycle=%d", cycles), Ephemeral: true}
		snapshot := live
		snapshot.Mode = platform.HostSnapshot
		snapshot.Occlude = platform.Rect{X: 40, Y: 35, W: 90, H: 75}
		onMain(t, func() {
			p.rec.events = nil
			p.w.SyncHosts([]platform.HostSpec{live})
			if err := p.w.HostCommand("web", platform.WebViewCommand{Kind: platform.WebViewCmdNavigate, URL: address}); err != nil {
				panic(err)
			}
		})
		awaitEvent("navigation", func(e platform.WebViewEvent) bool {
			return e.Kind == platform.WebViewEventLoad && e.Err == nil && e.URL == address
		})
		message := strconv.Itoa(cycles)
		onMain(t, func() {
			recordWebPID(p.w.webHosts["web"])
			if err := p.w.HostCommand("web", platform.WebViewCommand{Kind: platform.WebViewCmdPostMessage, Data: message}); err != nil {
				panic(err)
			}
		})
		awaitEvent("message round trip", func(e platform.WebViewEvent) bool {
			return e.Kind == platform.WebViewEventMessage && e.Data == "echo:"+message
		})
		onMain(t, func() { p.w.SyncHosts([]platform.HostSpec{snapshot}) })
		awaitEvent("snapshot", func(e platform.WebViewEvent) bool { return e.Kind == platform.WebViewEventSnapshot })
		onMain(t, func() {
			h := p.w.webHosts["web"]
			i := h.snapshot
			if i.Pixels == nil {
				panic("missing WebKit snapshot")
			}
			clearColor := scene.Color{R: .2, G: .2, B: .2, A: 1}
			sc.Reset(p.pw, p.ph, clearColor)
			key := uint64(cycles + 1)
			pixels := i.Pixels.(*image.RGBA)
			sc.AddImage(scene.Image{
				Bounds: scene.Rect{X: snapshot.Occlude.X * p.scale, Y: snapshot.Occlude.Y * p.scale, W: i.Region.W * p.scale, H: i.Region.H * p.scale},
				Src:    pixels, Key: key, Version: 1, Opacity: 1,
			})
			snapshotBytes = max(snapshotBytes, uint64(pixels.Bounds().Dx()*pixels.Bounds().Dy()*4))
			render := func(specs []platform.HostSpec) {
				if isVisible() != visible {
					wrongVisibility++
				}
				end := p.w.BeginHostFrame(specs)
				err := p.surface.Render(&sc, nil)
				if end != nil {
					end(err == nil)
				}
				switch {
				case err == nil:
					rendered++
				case errors.Is(err, gpu.ErrOccluded):
					occluded++
				case errors.Is(err, gpu.ErrSkipped):
					skipped++
				default:
					panic(err)
				}
				peakImageBytes = max(peakImageBytes, p.ctx.Stats().ImageCacheBytes)
			}
			render([]platform.HostSpec{snapshot})
			render([]platform.HostSpec{snapshot})
			render([]platform.HostSpec{live})
			p.w.SyncHosts([]platform.HostSpec{live})
			p.w.SyncHosts(nil)
			if len(p.w.webHosts) != 0 || len(webClips) != 0 || len(webDelegates) != 0 || len(h.blocks) != 0 {
				panic("host references still registered")
			}
			sc.Reset(p.pw, p.ph, clearColor)
			render(nil)
			p.ctx.ReleaseImages([]uint64{key})
		})
		cycles++
		time.Sleep(800 * time.Millisecond)
	}
	newPIDs := observe()
	summarize("end")
	slope := footprintSlope(samples, warmup.Minutes())
	missedVisible := visible && (skipped+occluded)*100 > rendered+skipped+occluded
	wrongOcclusion := !visible && (rendered != 0 || occluded == 0)
	converged := wrongVisibility == 0 && !missedVisible && !wrongOcclusion && slope <= .5 &&
		imageBytes == 0 && peakImageBytes <= snapshotBytes && len(newPIDs) == 0 && missedPIDs == 0
	t.Logf("finished %d cycles in %s; WebContent PIDs: %d distinct main frames, %d missing reads, %d seen in the non-baseline samples; footprint slope=%.3f MiB/min after %s converged=%v",
		cycles, time.Since(start).Round(time.Second), len(ownPIDs), missedPIDs, len(allNew), slope, warmup, converged)
	output, err := probeProcessTool("/usr/bin/leaks", 45*time.Second, "--list", "--fullStacks", "--noContent", pid)
	enduranceReport(t, "leaks", output)
	report, _, _ := strings.Cut(output, "\nBinary Images:")
	for _, line := range strings.Split(report, "\n") {
		if strings.Contains(line, " leaks for ") || strings.Contains(line, " leak for ") ||
			strings.Contains(line, "Process ") || strings.Contains(line, "Target Type:") ||
			strings.Contains(line, "Permission") || strings.Contains(line, "denied") || strings.Contains(line, "could not") {
			t.Log(line)
		}
	}
	if err != nil {
		t.Logf("leaks exit: %v", err)
	}
	if wrongVisibility != 0 {
		t.Errorf("window visibility did not match the group at %d render attempts", wrongVisibility)
	}
	if missedVisible {
		t.Errorf("more than 1%% of visible render attempts skipped (%d/%d)", skipped+occluded, rendered+skipped+occluded)
	}
	if wrongOcclusion {
		t.Errorf("occluded group rendered %d, returned ErrOccluded %d times", rendered, occluded)
	}
	if imageBytes != 0 || peakImageBytes > snapshotBytes {
		t.Errorf("image cache exceeded one live snapshot or did not release it: final=%d peak=%d snapshot=%d", imageBytes, peakImageBytes, snapshotBytes)
	}
	if len(newPIDs) != 0 {
		t.Logf("non-baseline WebContent PIDs at end: %v", newPIDs)
	}
}

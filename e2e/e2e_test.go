// Package e2e runs the example applications in real windows and drives them
// through the Agent protocol over stdio. Set AMBI_GUI_TESTS=1 to run (a
// display, a GPU adapter and wgpu-native are required).
package e2e

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"io"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/linuxsong/ambi/agent"
)

type app struct {
	cmd      *exec.Cmd
	c        *agent.Client
	waitDone chan struct{}
	waitErr  error
}

func start(t *testing.T, pkg string, args ...string) *app {
	t.Helper()
	cmd := exec.Command(build(t, pkg), args...)
	cmd.Env = append(os.Environ(), "AMBI_AGENT=stdio")
	return launch(t, cmd)
}

// build compiles the package (a path inside this module) for a real-window
// test and returns the binary. On a machine without Go (the Windows virtual
// machine of scripts/windows/vm-test.sh), AMBI_E2E_BIN names a directory of
// prebuilt binaries instead, named after the package path with "/" replaced
// by "_".
func build(t *testing.T, pkg string) string {
	t.Helper()
	if os.Getenv("AMBI_GUI_TESTS") != "1" {
		t.Skip("set AMBI_GUI_TESTS=1 to open real windows")
	}
	ext := ""
	if runtime.GOOS == "windows" {
		ext = ".exe"
	}
	if dir := os.Getenv("AMBI_E2E_BIN"); dir != "" {
		bin := filepath.Join(dir, strings.ReplaceAll(pkg, "/", "_")+ext)
		if _, err := os.Stat(bin); err != nil {
			t.Fatal(err)
		}
		return bin
	}
	bin := filepath.Join(t.TempDir(), filepath.Base(pkg)+ext)
	cmd := exec.Command("go", "build", "-o", bin, "github.com/linuxsong/ambi/"+pkg)
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		t.Fatal(err)
	}
	return bin
}

// launch starts cmd (whose environment must select AMBI_AGENT=stdio) and
// connects to it. Its stderr goes to the test's unless cmd.Stderr is set.
// Explicit os.Pipe pairs are used instead of StdoutPipe/StdinPipe so the single
// cmd.Wait goroutine never races with or closes the parent's reader/writer fds.
func launch(t *testing.T, cmd *exec.Cmd) *app {
	t.Helper()
	if cmd.Stderr == nil {
		cmd.Stderr = os.Stderr
	}
	inR, inW, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	outR, outW, err := os.Pipe()
	if err != nil {
		_ = inR.Close()
		_ = inW.Close()
		t.Fatal(err)
	}
	cmd.Stdin = inR
	cmd.Stdout = outW
	if err := cmd.Start(); err != nil {
		_ = inR.Close()
		_ = inW.Close()
		_ = outR.Close()
		_ = outW.Close()
		t.Fatal(err)
	}
	_ = inR.Close()
	_ = outW.Close()
	a := &app{cmd: cmd, c: agent.NewClient(outR, inW), waitDone: make(chan struct{})}
	go func() {
		a.waitErr = cmd.Wait()
		close(a.waitDone)
	}()
	t.Cleanup(func() {
		_ = inW.Close()
		select {
		case <-a.waitDone:
		default:
			if cmd.Process != nil {
				_ = cmd.Process.Kill()
			}
			<-a.waitDone
		}
		_ = outR.Close()
	})
	return a
}

// wait returns the single cmd.Wait outcome if the child exits within timeout.
func (a *app) wait(timeout time.Duration) (error, bool) {
	select {
	case <-a.waitDone:
		return a.waitErr, true
	case <-time.After(timeout):
		return nil, false
	}
}

func (a *app) hello(t *testing.T) {
	t.Helper()
	done := make(chan error, 1)
	go func() {
		_, err := a.c.Hello(agent.HelloParams{Client: "e2e", Capabilities: []string{agent.CapMutate}})
		done <- err
	}()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("app did not answer hello")
	}
}

// observe waits until a frame has been presented, the UI is idle, and the
// observed tree matches the settled wait revision.
func (a *app) observe(t *testing.T) agent.ObserveResult {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		if w, err := a.c.Wait(agent.WaitParams{Idle: true, TimeoutMS: 2000}); err == nil {
			obs, err := a.c.Observe(agent.ObserveParams{})
			if err == nil && obs.Frame > 0 && obs.Rev == w.Rev && !obs.Busy {
				return obs
			}
		}
		if time.Now().After(deadline) {
			t.Fatal("no frame was presented")
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// act runs p against a settled UI revision. If an asynchronous startup configure
// or platform resize commits a new frame before Act arrives (ErrStale, meaning
// the server rejected p without mutating state), act re-observes an idle
// revision and retries up to a small bound.
func (a *app) act(t *testing.T, p agent.ActParams) agent.ActResult {
	t.Helper()
	const maxStaleRetries = 5
	for attempt := 0; ; attempt++ {
		if p.Rev == 0 {
			p.Rev = a.observe(t).Rev
		}
		res, err := a.c.Act(p)
		if err == nil {
			return res
		}
		var ae *agent.Error
		if !errors.As(err, &ae) || ae.Code != agent.ErrStale || attempt >= maxStaleRetries {
			t.Fatal(err)
		}
		p.Rev = 0
	}
}

func TestTodoInWindow(t *testing.T) {
	a := start(t, "examples/todo", "-file", "")
	a.hello(t)
	obs := a.observe(t)
	if obs.Tree.Find("todo/new") == nil {
		t.Fatal("input missing")
	}
	res := a.act(t, agent.ActParams{Rev: obs.Rev, Target: "todo/new", Op: agent.OpSetValue, Value: json.RawMessage(`"From the agent"`)})
	if _, err := a.c.Invoke(agent.InvokeParams{Action: "todo.add", Target: "todo/new"}); err != nil {
		t.Fatal(err)
	}
	obs = a.observe(t)
	if obs.Rev <= res.Rev || obs.Tree.Find("todo/items/1/done") == nil {
		t.Fatalf("item not added (rev %d -> %d)", res.Rev, obs.Rev)
	}
	a.act(t, agent.ActParams{Rev: obs.Rev, Target: "todo/items/1/done", Op: agent.OpActivate})
	obs = a.observe(t)
	if n := obs.Tree.Find("todo/items/1/done"); n.Checked == nil || !*n.Checked {
		t.Fatal("checkbox not toggled")
	}
	frame := obs.Frame
	// Hovering and resizing keep presenting frames in the real window.
	if obs.Frame < 2 || frame == 0 {
		t.Fatalf("frames presented: %d", obs.Frame)
	}
}

func TestGalleryInWindow(t *testing.T) {
	a := start(t, "examples/gallery")
	a.hello(t)
	obs := a.observe(t)
	for _, id := range []string{"gallery/nav/text", "gallery/nav/layout", "gallery/nav/list", "gallery/nav/controls"} {
		a.act(t, agent.ActParams{Rev: obs.Rev, Target: id, Op: agent.OpActivate})
		obs = a.observe(t)
	}
	if obs.Tree.Find("gallery/page/controls/primary") == nil {
		t.Fatal("controls page not shown")
	}
}

var _ = io.EOF

// shot saves a screenshot to $AMBI_E2E_SHOTS (when set) and checks it is not blank.
func (a *app) shot(t *testing.T, name string) {
	t.Helper()
	res, err := a.c.Screenshot(agent.ScreenshotParams{})
	if err != nil {
		t.Fatalf("screenshot: %v", err)
	}
	img, err := png.Decode(bytes.NewReader(res.PNG))
	if err != nil {
		t.Fatal(err)
	}
	colors := map[color.RGBA]bool{}
	b := img.Bounds()
	for y := b.Min.Y; y < b.Max.Y; y += 7 {
		for x := b.Min.X; x < b.Max.X; x += 7 {
			colors[color.RGBAModel.Convert(img.At(x, y)).(color.RGBA)] = true
		}
	}
	if len(colors) < 8 {
		t.Fatalf("%s looks blank: %d colors", name, len(colors))
	}
	if dir := os.Getenv("AMBI_E2E_SHOTS"); dir != "" {
		os.MkdirAll(dir, 0o755)
		os.WriteFile(filepath.Join(dir, name+".png"), res.PNG, 0o644)
	}
}

func TestScreenshots(t *testing.T) {
	a := start(t, "examples/logviewer", "-generate", "50000")
	a.hello(t)
	a.act(t, agent.ActParams{Target: "viewer/toolbar/level-ERROR", Op: agent.OpActivate})
	a.observe(t)
	a.shot(t, "logviewer")
	g := start(t, "examples/gallery")
	g.hello(t)
	g.observe(t)
	g.shot(t, "gallery")
}

func (a *app) waitObs(t *testing.T, cond func(agent.ObserveResult) bool) agent.ObserveResult {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		obs := a.observe(t)
		if cond(obs) {
			return obs
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for UI condition (rev=%d, frame=%d)", obs.Rev, obs.Frame)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func (a *app) decodeScreenshot(t *testing.T, name string) image.Image {
	t.Helper()
	res, err := a.c.Screenshot(agent.ScreenshotParams{})
	if err != nil {
		t.Fatalf("screenshot %s: %v", name, err)
	}
	if dir := os.Getenv("AMBI_E2E_SHOTS"); dir != "" {
		os.MkdirAll(dir, 0o755)
		os.WriteFile(filepath.Join(dir, name+".png"), res.PNG, 0o644)
	}
	img, err := png.Decode(bytes.NewReader(res.PNG))
	if err != nil {
		t.Fatalf("decode %s: %v", name, err)
	}
	return img
}

// waitScreenshot polls screenshots until check(obs, img) succeeds or timeout expires.
// Agent Wait(Idle) intentionally does not block on running animations (such as Enter/Exit
// Fade), so on slow software renderers (lavapipe) a fixed sleep can capture a mid-fade frame.
func (a *app) waitScreenshot(t *testing.T, name string, timeout time.Duration, check func(agent.ObserveResult, image.Image) (bool, string)) (agent.ObserveResult, image.Image) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	var lastMsg string
	for {
		obs := a.observe(t)
		img := a.decodeScreenshot(t, name)
		ok, msg := check(obs, img)
		if ok {
			return obs, img
		}
		lastMsg = msg
		if time.Now().After(deadline) {
			t.Fatalf("%s", lastMsg)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func rectInImage(img image.Image, root *agent.Node, b [4]float32) image.Rectangle {
	ib := img.Bounds()
	sx := float64(ib.Dx()) / float64(root.Bounds[2])
	sy := float64(ib.Dy()) / float64(root.Bounds[3])
	x0 := ib.Min.X + int(float64(b[0])*sx+0.5)
	y0 := ib.Min.Y + int(float64(b[1])*sy+0.5)
	x1 := ib.Min.X + int(float64(b[0]+b[2])*sx+0.5)
	y1 := ib.Min.Y + int(float64(b[1]+b[3])*sy+0.5)
	return image.Rect(x0, y0, x1, y1).Intersect(ib)
}

func colorDistRGB(a, b color.RGBA) int {
	abs := func(v int) int {
		if v < 0 {
			return -v
		}
		return v
	}
	return abs(int(a.R)-int(b.R)) + abs(int(a.G)-int(b.G)) + abs(int(a.B)-int(b.B))
}

func boxModeBG(img image.Image, r image.Rectangle) color.RGBA {
	counts := map[color.RGBA]int{}
	var mode color.RGBA
	best := 0
	for y := r.Min.Y; y < r.Max.Y; y += 2 {
		for x := r.Min.X; x < r.Max.X; x += 2 {
			c := color.RGBAModel.Convert(img.At(x, y)).(color.RGBA)
			counts[c]++
			if counts[c] > best {
				best = counts[c]
				mode = c
			}
		}
	}
	return mode
}

func countHorizontalInk(img image.Image, root *agent.Node, bounds [4]float32) (leftInk, rightInk int) {
	r := rectInImage(img, root, bounds)
	sx := float64(img.Bounds().Dx()) / float64(root.Bounds[2])
	insetX := int(22*sx + 0.5)
	if r.Dx() > insetX*4 && r.Dy() > 8 {
		r = image.Rect(r.Min.X+insetX, r.Min.Y+2, r.Max.X-insetX, r.Max.Y-2)
	}
	bg := boxModeBG(img, r)
	midX := (r.Min.X + r.Max.X) / 2
	for y := r.Min.Y; y < r.Max.Y; y++ {
		for x := r.Min.X; x < r.Max.X; x++ {
			c := color.RGBAModel.Convert(img.At(x, y)).(color.RGBA)
			if colorDistRGB(c, bg) > 24 {
				if x < midX {
					leftInk++
				} else {
					rightInk++
				}
			}
		}
	}
	return leftInk, rightInk
}

func sampleRowEmptyBG(img image.Image, root *agent.Node, bounds [4]float32, rtl bool) color.RGBA {
	r := rectInImage(img, root, bounds)
	frac := 0.85
	if rtl {
		frac = 0.15
	}
	cx := r.Min.X + int(float64(r.Dx())*frac)
	cy := (r.Min.Y + r.Max.Y) / 2
	patch := image.Rect(cx-6, cy-3, cx+6, cy+3).Intersect(r)
	if patch.Empty() {
		patch = r
	}
	return boxModeBG(img, patch)
}

func TestGallerySectionHeadersRTLInWindow(t *testing.T) {
	a := start(t, "examples/gallery")
	a.hello(t)
	obs := a.observe(t)

	checkForms := func(rtl bool) {
		t.Helper()
		if _, err := a.c.Act(agent.ActParams{Rev: obs.Rev, Target: "gallery/nav/forms", Op: agent.OpActivate}); err != nil {
			t.Fatalf("activate forms (rtl=%v): %v", rtl, err)
		}
		obs = a.waitObs(t, func(o agent.ObserveResult) bool {
			page := o.Tree.Find("gallery/page")
			p := o.Tree.Find("gallery/page/forms/sec-profile")
			s := o.Tree.Find("gallery/page/forms/sec-subscription")
			if page == nil || p == nil || s == nil {
				return false
			}
			return (o.Tree.Find("gallery/nav").Bounds[0] > page.Bounds[0]) == rtl
		})
		page := obs.Tree.Find("gallery/page")
		secProfile := obs.Tree.Find("gallery/page/forms/sec-profile")
		secSub := obs.Tree.Find("gallery/page/forms/sec-subscription")
		for name, n := range map[string]*agent.Node{"sec-profile": secProfile, "sec-subscription": secSub} {
			if n.Role != "heading" {
				t.Fatalf("rtl=%v %s role = %q, want heading", rtl, name, n.Role)
			}
			if n.Bounds[0] < page.Bounds[0] || n.Bounds[0]+n.Bounds[2] > page.Bounds[0]+page.Bounds[2]+1 {
				t.Fatalf("rtl=%v %s bounds %v outside page %v", rtl, name, n.Bounds, page.Bounds)
			}
		}
		if secProfile.Bounds[1] >= secSub.Bounds[1] {
			t.Fatalf("rtl=%v profile Y=%v >= subscription Y=%v", rtl, secProfile.Bounds[1], secSub.Bounds[1])
		}
		suffix := "ltr"
		if rtl {
			suffix = "rtl"
		}
		img := a.decodeScreenshot(t, "section-headers-forms-"+suffix)
		for _, tc := range []struct {
			name string
			node *agent.Node
		}{
			{"sec-profile", secProfile},
			{"sec-subscription", secSub},
		} {
			left, right := countHorizontalInk(img, obs.Tree, tc.node.Bounds)
			if !rtl && (left == 0 || left <= right*4) {
				t.Fatalf("LTR %s ink left=%d right=%d, want left-aligned", tc.name, left, right)
			}
			if rtl && (right == 0 || right <= left*4) {
				t.Fatalf("RTL %s ink left=%d right=%d, want right-aligned", tc.name, left, right)
			}
		}
	}

	checkList := func(rtl bool) {
		t.Helper()
		if _, err := a.c.Act(agent.ActParams{Rev: obs.Rev, Target: "gallery/nav/list", Op: agent.OpActivate}); err != nil {
			t.Fatalf("activate list (rtl=%v): %v", rtl, err)
		}
		obs = a.waitObs(t, func(o agent.ObserveResult) bool {
			page := o.Tree.Find("gallery/page")
			rows := o.Tree.Find("gallery/page/vlist/rows")
			hdr := o.Tree.Find("gallery/page/vlist/rows/sec-ERROR")
			if page == nil || rows == nil || hdr == nil {
				return false
			}
			return (o.Tree.Find("gallery/nav").Bounds[0] > page.Bounds[0]) == rtl
		})
		rows := obs.Tree.Find("gallery/page/vlist/rows")
		if rows.Count == nil || *rows.Count != 5000 {
			t.Fatalf("rtl=%v list Count = %v, want 5000", rtl, rows.Count)
		}
		for _, sid := range []string{"sec-ERROR", "sec-WARN"} {
			h := obs.Tree.Find("gallery/page/vlist/rows/" + sid)
			if h == nil || h.Role != "heading" || h.Index != nil {
				t.Fatalf("rtl=%v header %s = %+v, want heading with nil Index", rtl, sid, h)
			}
		}
		for key, wantIdx := range map[string]int{"0": 0, "2": 2, "3": 3} {
			r := obs.Tree.Find("gallery/page/vlist/rows/" + key)
			if r == nil || r.Role != "row" || r.Index == nil || *r.Index != wantIdx {
				t.Fatalf("rtl=%v row %s = %+v, want row Index=%d", rtl, key, r, wantIdx)
			}
		}
		prevStatus := obs.Tree.Find("gallery/page/vlist/status").Label
		if _, err := a.c.Act(agent.ActParams{Rev: obs.Rev, Target: "gallery/page/vlist/rows/sec-ERROR", Op: agent.OpSelect}); err == nil {
			t.Fatalf("rtl=%v OpSelect on sec-ERROR succeeded unexpectedly", rtl)
		}
		obs = a.observe(t)
		if got := obs.Tree.Find("gallery/page/vlist/status").Label; got != prevStatus {
			t.Fatalf("rtl=%v OpSelect error mutated status %q -> %q", rtl, prevStatus, got)
		}
		if _, err := a.c.Act(agent.ActParams{Rev: obs.Rev, Target: "gallery/page/vlist/rows/3", Op: agent.OpSelect}); err != nil {
			t.Fatalf("rtl=%v OpSelect on row 3 failed: %v", rtl, err)
		}
		obs = a.waitObs(t, func(o agent.ObserveResult) bool {
			st := o.Tree.Find("gallery/page/vlist/status")
			r3 := o.Tree.Find("gallery/page/vlist/rows/3")
			return st != nil && st.Label == "Selected row 3" && r3 != nil && r3.Selected
		})

		suffix := "ltr"
		if rtl {
			suffix = "rtl"
		}
		img := a.decodeScreenshot(t, "section-headers-list-"+suffix)
		hdrNode := obs.Tree.Find("gallery/page/vlist/rows/sec-ERROR")
		row0Node := obs.Tree.Find("gallery/page/vlist/rows/0")
		row3Node := obs.Tree.Find("gallery/page/vlist/rows/3")
		left, right := countHorizontalInk(img, obs.Tree, hdrNode.Bounds)
		if !rtl && (left == 0 || left <= right*4) {
			t.Fatalf("LTR list sec-ERROR ink left=%d right=%d, want left-aligned", left, right)
		}
		if rtl && (right == 0 || right <= left*4) {
			t.Fatalf("RTL list sec-ERROR ink left=%d right=%d, want right-aligned", left, right)
		}
		hdrBG := sampleRowEmptyBG(img, obs.Tree, hdrNode.Bounds, rtl)
		r0BG := sampleRowEmptyBG(img, obs.Tree, row0Node.Bounds, rtl)
		r3BG := sampleRowEmptyBG(img, obs.Tree, row3Node.Bounds, rtl)
		if d := colorDistRGB(hdrBG, r0BG); d > 6 {
			t.Fatalf("rtl=%v header empty BG %v != unselected row 0 BG %v (dist=%d)", rtl, hdrBG, r0BG, d)
		}
		if d := colorDistRGB(hdrBG, r3BG); d <= 12 {
			t.Fatalf("rtl=%v selected row 3 BG %v too close to header BG %v (dist=%d)", rtl, r3BG, hdrBG, d)
		}
	}

	checkForms(false)
	checkList(false)

	if _, err := a.c.Act(agent.ActParams{Rev: obs.Rev, Target: "gallery/nav/rtl", Op: agent.OpToggle}); err != nil {
		t.Fatalf("toggle rtl: %v", err)
	}
	obs = a.waitObs(t, func(o agent.ObserveResult) bool {
		rtlBox := o.Tree.Find("gallery/nav/rtl")
		return rtlBox != nil && rtlBox.Checked != nil && *rtlBox.Checked
	})

	checkList(true)
	checkForms(true)
}

type e2eInkGrid struct {
	w, h int
	data []int
}

func mirrorE2EInkGrid(g e2eInkGrid) e2eInkGrid {
	out := e2eInkGrid{w: g.w, h: g.h, data: make([]int, len(g.data))}
	for y := range g.h {
		for x := range g.w {
			out.data[y*g.w+(g.w-1-x)] = g.data[y*g.w+x]
		}
	}
	return out
}

func bestE2EInkShiftDiff(a, b e2eInkGrid) float64 {
	total := 0
	for _, v := range a.data {
		total += v
	}
	for _, v := range b.data {
		total += v
	}
	if total == 0 {
		return 1
	}
	best := math.MaxInt
	for dy := -2; dy <= 2; dy++ {
		for dx := -2; dx <= 2; dx++ {
			diff := 0
			maxW := max(a.w, b.w)
			maxH := max(a.h, b.h)
			for y := -2; y < maxH+2; y++ {
				for x := -2; x < maxW+2; x++ {
					va, vb := 0, 0
					if x >= 0 && x < a.w && y >= 0 && y < a.h {
						va = a.data[y*a.w+x]
					}
					bx, by := x-dx, y-dy
					if bx >= 0 && bx < b.w && by >= 0 && by < b.h {
						vb = b.data[by*b.w+bx]
					}
					d := va - vb
					if d < 0 {
						d = -d
					}
					diff += d
				}
			}
			if diff < best {
				best = diff
			}
		}
	}
	return float64(best) / float64(total)
}

func extractSubBoxInkGrid(img image.Image, root *agent.Node, bounds [4]float32, bg color.RGBA) (e2eInkGrid, int) {
	r := rectInImage(img, root, bounds)
	minX, minY, maxX, maxY := r.Max.X, r.Max.Y, r.Min.X-1, r.Min.Y-1
	hits := 0
	for y := r.Min.Y; y < r.Max.Y; y++ {
		for x := r.Min.X; x < r.Max.X; x++ {
			c := color.RGBAModel.Convert(img.At(x, y)).(color.RGBA)
			if colorDistRGB(c, bg) > 24 {
				hits++
				minX = min(minX, x)
				minY = min(minY, y)
				maxX = max(maxX, x)
				maxY = max(maxY, y)
			}
		}
	}
	if maxX < minX || maxY < minY {
		return e2eInkGrid{}, 0
	}
	g := e2eInkGrid{w: maxX - minX + 1, h: maxY - minY + 1, data: make([]int, (maxX-minX+1)*(maxY-minY+1))}
	for y := minY; y <= maxY; y++ {
		for x := minX; x <= maxX; x++ {
			c := color.RGBAModel.Convert(img.At(x, y)).(color.RGBA)
			if d := colorDistRGB(c, bg); d > 12 {
				g.data[(y-minY)*g.w+(x-minX)] = d
			}
		}
	}
	return g, hits
}

func TestGalleryDisclosureRTLInWindow(t *testing.T) {
	a := start(t, "examples/gallery")
	a.hello(t)
	obs := a.observe(t)

	insideVertically := func(page, child [4]float32) bool {
		return child[1] >= page[1]-1 && child[1]+child[3] <= page[1]+page[3]+1
	}

	var collapsedIcon, expandedIcon map[bool]e2eInkGrid
	collapsedIcon = map[bool]e2eInkGrid{}
	expandedIcon = map[bool]e2eInkGrid{}

	checkDisclosure := func(rtl bool) {
		t.Helper()
		suffix := "ltr"
		if rtl {
			suffix = "rtl"
		}
		if _, err := a.c.Act(agent.ActParams{Rev: obs.Rev, Target: "gallery/nav/controls", Op: agent.OpActivate}); err != nil {
			t.Fatalf("activate controls (%s): %v", suffix, err)
		}
		obs = a.waitObs(t, func(o agent.ObserveResult) bool {
			page := o.Tree.Find("gallery/page")
			title := o.Tree.Find("gallery/page/controls/details/title")
			nav := o.Tree.Find("gallery/nav")
			return page != nil && title != nil && nav != nil && (nav.Bounds[0] > page.Bounds[0]) == rtl
		})
		if _, err := a.c.Act(agent.ActParams{Rev: obs.Rev, Target: "gallery/page/controls/details/title", Op: agent.OpScrollTo}); err != nil {
			t.Fatalf("scroll disclosure title (%s): %v", suffix, err)
		}
		obs = a.waitObs(t, func(o agent.ObserveResult) bool {
			page := o.Tree.Find("gallery/page")
			title := o.Tree.Find("gallery/page/controls/details/title")
			return page != nil && title != nil && insideVertically(page.Bounds, title.Bounds)
		})

		title := obs.Tree.Find("gallery/page/controls/details/title")
		if title.Role != "button" || title.Label != "More details" || title.Expanded == nil || *title.Expanded {
			t.Fatalf("%s initial collapsed title = %+v", suffix, title)
		}
		if obs.Tree.Find("gallery/page/controls/details/content/note") != nil {
			t.Fatalf("%s collapsed content unexpectedly in tree", suffix)
		}

		imgCollapsed := a.decodeScreenshot(t, "disclosure-collapsed-"+suffix)
		left, right := countHorizontalInk(imgCollapsed, obs.Tree, title.Bounds)
		if !rtl && (left == 0 || left <= right*3) {
			t.Fatalf("%s collapsed title ink left=%d right=%d, want left-aligned", suffix, left, right)
		}
		if rtl && (right == 0 || right <= left*3) {
			t.Fatalf("%s collapsed title ink left=%d right=%d, want right-aligned", suffix, left, right)
		}

		iconRect := func(b [4]float32, iconOnRight bool) [4]float32 {
			if iconOnRight {
				return [4]float32{b[0] + b[2] - 23, b[1] + 2, 18, b[3] - 4}
			}
			return [4]float32{b[0] + 5, b[1] + 2, 18, b[3] - 4}
		}
		titleBG := sampleRowEmptyBG(imgCollapsed, obs.Tree, title.Bounds, rtl)
		iconGrid, iconHits := extractSubBoxInkGrid(imgCollapsed, obs.Tree, iconRect(title.Bounds, rtl), titleBG)
		_, oppHits := extractSubBoxInkGrid(imgCollapsed, obs.Tree, iconRect(title.Bounds, !rtl), titleBG)
		if iconHits < 10 || oppHits > 2 {
			t.Fatalf("%s collapsed icon hits=%d oppHits=%d (bounds=%v)", suffix, iconHits, oppHits, title.Bounds)
		}
		collapsedIcon[rtl] = iconGrid

		// Expand via Agent OpExpand and scroll content into view.
		if _, err := a.c.Act(agent.ActParams{Rev: obs.Rev, Target: "gallery/page/controls/details/title", Op: agent.OpExpand}); err != nil {
			t.Fatalf("%s OpExpand: %v", suffix, err)
		}
		obs = a.waitObs(t, func(o agent.ObserveResult) bool {
			tNode := o.Tree.Find("gallery/page/controls/details/title")
			nNode := o.Tree.Find("gallery/page/controls/details/content/note")
			return tNode != nil && tNode.Expanded != nil && *tNode.Expanded && nNode != nil
		})
		if _, err := a.c.Act(agent.ActParams{Rev: obs.Rev, Target: "gallery/page/controls/details/content/note", Op: agent.OpScrollTo}); err != nil {
			t.Fatalf("%s scroll note: %v", suffix, err)
		}
		obs = a.waitObs(t, func(o agent.ObserveResult) bool {
			page := o.Tree.Find("gallery/page")
			tNode := o.Tree.Find("gallery/page/controls/details/title")
			nNode := o.Tree.Find("gallery/page/controls/details/content/note")
			return page != nil && tNode != nil && nNode != nil && insideVertically(page.Bounds, nNode.Bounds)
		})

		titleExp := obs.Tree.Find("gallery/page/controls/details/title")
		noteExp := obs.Tree.Find("gallery/page/controls/details/content/note")
		pageExp := obs.Tree.Find("gallery/page")
		if noteExp.Bounds[1] < titleExp.Bounds[1]+titleExp.Bounds[3]-1 {
			t.Fatalf("%s expanded note %v above title %v", suffix, noteExp.Bounds, titleExp.Bounds)
		}
		if noteExp.Bounds[0] < pageExp.Bounds[0]-1 || noteExp.Bounds[0]+noteExp.Bounds[2] > pageExp.Bounds[0]+pageExp.Bounds[2]+1 {
			t.Fatalf("%s expanded note %v overflows page %v", suffix, noteExp.Bounds, pageExp.Bounds)
		}

		stripRect := func(tBounds [4]float32) [4]float32 {
			return [4]float32{tBounds[0], tBounds[1] + tBounds[3] + 5, tBounds[2], 10}
		}
		var (
			expIconGrid  e2eInkGrid
			noteBG       color.RGBA
			expStripHits int
		)
		obs, _ = a.waitScreenshot(t, "disclosure-expanded-"+suffix, 3*time.Second, func(o agent.ObserveResult, img image.Image) (bool, string) {
			tNode := o.Tree.Find("gallery/page/controls/details/title")
			nNode := o.Tree.Find("gallery/page/controls/details/content/note")
			if tNode == nil || nNode == nil {
				return false, suffix + " missing disclosure nodes while waiting for expanded fade"
			}
			tBG := sampleRowEmptyBG(img, o.Tree, tNode.Bounds, rtl)
			grid, hits := extractSubBoxInkGrid(img, o.Tree, iconRect(tNode.Bounds, rtl), tBG)
			if hits < 10 {
				return false, fmt.Sprintf("%s expanded icon hits=%d", suffix, hits)
			}
			if diff := bestE2EInkShiftDiff(collapsedIcon[rtl], grid); diff < 0.25 {
				return false, fmt.Sprintf("%s expanded icon did not switch from chevron-forward to chevron-down (diff=%.3f)", suffix, diff)
			}
			nBG := sampleRowEmptyBG(img, o.Tree, nNode.Bounds, !rtl)
			_, stripHits := extractSubBoxInkGrid(img, o.Tree, stripRect(tNode.Bounds), nBG)
			if stripHits < 20 {
				return false, fmt.Sprintf("%s expanded strip below title had only %d ink pixels, want >= 20", suffix, stripHits)
			}
			expIconGrid = grid
			noteBG = nBG
			expStripHits = stripHits
			return true, ""
		})
		expandedIcon[rtl] = expIconGrid

		// Collapse via Agent OpCollapse and wait for Exit(Fade) ghost to clear.
		if _, err := a.c.Act(agent.ActParams{Rev: obs.Rev, Target: "gallery/page/controls/details/title", Op: agent.OpCollapse}); err != nil {
			t.Fatalf("%s OpCollapse: %v", suffix, err)
		}
		obs = a.waitObs(t, func(o agent.ObserveResult) bool {
			tNode := o.Tree.Find("gallery/page/controls/details/title")
			nNode := o.Tree.Find("gallery/page/controls/details/content/note")
			return tNode != nil && tNode.Expanded != nil && !*tNode.Expanded && nNode == nil
		})
		obs, _ = a.waitScreenshot(t, "disclosure-recollapsed-"+suffix, 3*time.Second, func(o agent.ObserveResult, img image.Image) (bool, string) {
			tAfter := o.Tree.Find("gallery/page/controls/details/title")
			if tAfter == nil {
				return false, suffix + " missing disclosure title after collapse"
			}
			tAfterBG := sampleRowEmptyBG(img, o.Tree, tAfter.Bounds, rtl)
			afterGrid, afterHits := extractSubBoxInkGrid(img, o.Tree, iconRect(tAfter.Bounds, rtl), tAfterBG)
			if afterHits < 10 {
				return false, fmt.Sprintf("%s recollapsed icon hits=%d", suffix, afterHits)
			}
			if diff := bestE2EInkShiftDiff(collapsedIcon[rtl], afterGrid); diff > 0.15 {
				return false, fmt.Sprintf("%s recollapsed icon did not match collapsed chevron (diff=%.3f)", suffix, diff)
			}
			_, afterStripHits := extractSubBoxInkGrid(img, o.Tree, stripRect(tAfter.Bounds), noteBG)
			if afterStripHits > expStripHits/5 {
				return false, fmt.Sprintf("%s collapsed strip below title retained ink: before=%d after=%d", suffix, expStripHits, afterStripHits)
			}
			return true, ""
		})
	}

	checkDisclosure(false)

	if _, err := a.c.Act(agent.ActParams{Rev: obs.Rev, Target: "gallery/nav/rtl", Op: agent.OpToggle}); err != nil {
		t.Fatalf("toggle rtl: %v", err)
	}
	obs = a.waitObs(t, func(o agent.ObserveResult) bool {
		rtlBox := o.Tree.Find("gallery/nav/rtl")
		return rtlBox != nil && rtlBox.Checked != nil && *rtlBox.Checked
	})

	checkDisclosure(true)

	// Cross-direction pixel verification: RTL collapsed chevron is the horizontal mirror of LTR.
	direct := bestE2EInkShiftDiff(collapsedIcon[false], collapsedIcon[true])
	mirrored := bestE2EInkShiftDiff(mirrorE2EInkGrid(collapsedIcon[false]), collapsedIcon[true])
	if mirrored >= direct*0.55 || mirrored > 0.25 {
		t.Fatalf("RTL collapsed chevron not horizontally mirrored across real window rendering: mirrored=%.3f direct=%.3f", mirrored, direct)
	}
	if openDiff := bestE2EInkShiftDiff(expandedIcon[false], expandedIcon[true]); openDiff > 0.25 {
		t.Fatalf("LTR/RTL expanded chevron mismatch: diff=%.3f", openDiff)
	}
}

func TestGalleryPopoverRTLInWindow(t *testing.T) {
	a := start(t, "examples/gallery")
	a.hello(t)
	obs := a.observe(t)

	insideVertically := func(page, child [4]float32) bool {
		return child[1] >= page[1]-1 && child[1]+child[3] <= page[1]+page[3]+1
	}
	countRectPixelDiffs := func(aImg, bImg image.Image, root *agent.Node, bounds [4]float32, minDist int) (diffs, total int) {
		r := rectInImage(aImg, root, bounds)
		for y := r.Min.Y; y < r.Max.Y; y++ {
			for x := r.Min.X; x < r.Max.X; x++ {
				ca := color.RGBAModel.Convert(aImg.At(x, y)).(color.RGBA)
				cb := color.RGBAModel.Convert(bImg.At(x, y)).(color.RGBA)
				total++
				if colorDistRGB(ca, cb) >= minDist {
					diffs++
				}
			}
		}
		return diffs, total
	}

	checkPopover := func(rtl bool) {
		t.Helper()
		suffix := "ltr"
		if rtl {
			suffix = "rtl"
		}
		if _, err := a.c.Act(agent.ActParams{Rev: obs.Rev, Target: "gallery/nav/controls", Op: agent.OpActivate}); err != nil {
			t.Fatalf("activate controls (%s): %v", suffix, err)
		}
		obs = a.waitObs(t, func(o agent.ObserveResult) bool {
			page := o.Tree.Find("gallery/page")
			trig := o.Tree.Find("gallery/page/controls/pop-trigger")
			nav := o.Tree.Find("gallery/nav")
			return page != nil && trig != nil && nav != nil && (nav.Bounds[0] > page.Bounds[0]) == rtl
		})
		if _, err := a.c.Act(agent.ActParams{Rev: obs.Rev, Target: "gallery/page/controls/pop-trigger", Op: agent.OpScrollTo}); err != nil {
			t.Fatalf("scroll pop-trigger (%s): %v", suffix, err)
		}
		obs = a.waitObs(t, func(o agent.ObserveResult) bool {
			page := o.Tree.Find("gallery/page")
			trig := o.Tree.Find("gallery/page/controls/pop-trigger")
			return page != nil && trig != nil && insideVertically(page.Bounds, trig.Bounds)
		})
		if obs.Tree.Find("gallery/page/controls/filter") != nil {
			t.Fatalf("%s popover unexpectedly open initially", suffix)
		}
		imgClosed := a.decodeScreenshot(t, "popover-closed-"+suffix)

		// Open popover via trigger button and verify FocusOnOpen(true) focuses first control.
		if _, err := a.c.Act(agent.ActParams{Rev: obs.Rev, Target: "gallery/page/controls/pop-trigger", Op: agent.OpActivate}); err != nil {
			t.Fatalf("%s open popover: %v", suffix, err)
		}
		obs = a.waitObs(t, func(o agent.ObserveResult) bool {
			pop := o.Tree.Find("gallery/page/controls/filter")
			chk := o.Tree.Find("gallery/page/controls/filter/enabled")
			return pop != nil && chk != nil && o.Focus == "gallery/page/controls/filter/enabled"
		})

		pop := obs.Tree.Find("gallery/page/controls/filter")
		trig := obs.Tree.Find("gallery/page/controls/pop-trigger")
		chk := obs.Tree.Find("gallery/page/controls/filter/enabled")
		kw := obs.Tree.Find("gallery/page/controls/filter/keyword")
		if pop == nil || trig == nil || chk == nil || kw == nil {
			t.Fatalf("%s missing popover nodes after open", suffix)
		}
		if pop.Role != "dialog" || pop.Label != "Quick filter" {
			t.Fatalf("%s popover role/label = (%q, %q), want (dialog, Quick filter)", suffix, pop.Role, pop.Label)
		}
		if pop.Bounds[0] < obs.Tree.Bounds[0]-1 || pop.Bounds[0]+pop.Bounds[2] > obs.Tree.Bounds[0]+obs.Tree.Bounds[2]+1 ||
			pop.Bounds[1] < obs.Tree.Bounds[1]-1 || pop.Bounds[1]+pop.Bounds[3] > obs.Tree.Bounds[1]+obs.Tree.Bounds[3]+1 {
			t.Fatalf("%s popover %v overflows window %v", suffix, pop.Bounds, obs.Tree.Bounds)
		}
		above := pop.Bounds[1]+pop.Bounds[3] <= trig.Bounds[1]-3
		below := pop.Bounds[1] >= trig.Bounds[1]+trig.Bounds[3]+3
		if !above && !below {
			t.Fatalf("%s popover %v overlaps trigger %v vertically", suffix, pop.Bounds, trig.Bounds)
		}
		if !rtl && math.Abs(float64(pop.Bounds[0]-trig.Bounds[0])) > 2.5 {
			t.Fatalf("LTR popover left edge %v != trigger left edge %v", pop.Bounds[0], trig.Bounds[0])
		}
		if rtl && math.Abs(float64((pop.Bounds[0]+pop.Bounds[2])-(trig.Bounds[0]+trig.Bounds[2]))) > 2.5 {
			t.Fatalf("RTL popover right edge %v != trigger right edge %v", pop.Bounds[0]+pop.Bounds[2], trig.Bounds[0]+trig.Bounds[2])
		}

		popInterior := [4]float32{pop.Bounds[0] + 2, pop.Bounds[1] + 2, pop.Bounds[2] - 4, pop.Bounds[3] - 4}
		// Shadow band directly below popover card (within Gap(6) or open space below).
		shadowBand := [4]float32{pop.Bounds[0] + 12, pop.Bounds[1] + pop.Bounds[3] + 1, pop.Bounds[2] - 24, 4}
		obs, _ = a.waitScreenshot(t, "popover-open-"+suffix, 3*time.Second, func(o agent.ObserveResult, img image.Image) (bool, string) {
			if diffs, total := countRectPixelDiffs(img, imgClosed, o.Tree, popInterior, 8); total == 0 || diffs*5 < total {
				return false, fmt.Sprintf("%s popover interior rendered diff too small: %d/%d", suffix, diffs, total)
			}
			if sDiffs, _ := countRectPixelDiffs(img, imgClosed, o.Tree, shadowBand, 3); sDiffs < 10 {
				return false, fmt.Sprintf("%s popover shadow band below card barely changed: %d", suffix, sDiffs)
			}
			cNode := o.Tree.Find("gallery/page/controls/filter/enabled")
			if cNode == nil {
				return false, suffix + " missing popover checkbox while waiting for open fade"
			}
			left, right := countHorizontalInk(img, o.Tree, cNode.Bounds)
			if !rtl && (left == 0 || left <= right*2) {
				return false, fmt.Sprintf("LTR popover checkbox ink left=%d right=%d, want left > right*2", left, right)
			}
			if rtl && (right == 0 || right <= left*2) {
				return false, fmt.Sprintf("RTL popover checkbox ink left=%d right=%d, want right > left*2", left, right)
			}
			return true, ""
		})

		// Interact inside popover: toggle checkbox and type keyword.
		if _, err := a.c.Act(agent.ActParams{Rev: obs.Rev, Target: "gallery/page/controls/filter/enabled", Op: agent.OpToggle}); err != nil {
			t.Fatalf("%s OpToggle enabled: %v", suffix, err)
		}
		if !rtl {
			obs = a.waitObs(t, func(o agent.ObserveResult) bool {
				st := o.Tree.Find("gallery/page/controls/pop-status")
				return st != nil && st.Label == "Filter: only active"
			})
			if _, err := a.c.Act(agent.ActParams{
				Rev: obs.Rev, Target: "gallery/page/controls/filter/keyword", Op: agent.OpSetValue, Value: []byte(`"ui"`),
			}); err != nil {
				t.Fatalf("%s OpSetValue keyword: %v", suffix, err)
			}
			obs = a.waitObs(t, func(o agent.ObserveResult) bool {
				st := o.Tree.Find("gallery/page/controls/pop-status")
				return st != nil && st.Label == `Filter: only active, keyword "ui"`
			})
		} else {
			obs = a.waitObs(t, func(o agent.ObserveResult) bool {
				st := o.Tree.Find("gallery/page/controls/pop-status")
				return st != nil && st.Label == `Filter: all, keyword "ui"`
			})
		}

		// D057 focus-move exception: moving focus outside does NOT dismiss Popover.
		if _, err := a.c.Act(agent.ActParams{Rev: obs.Rev, Target: "gallery/nav/controls", Op: agent.OpFocus}); err != nil {
			t.Fatalf("%s OpFocus outside: %v", suffix, err)
		}
		obs = a.waitObs(t, func(o agent.ObserveResult) bool {
			return o.Focus == "gallery/nav/controls"
		})
		time.Sleep(60 * time.Millisecond)
		obs = a.observe(t)
		if obs.Tree.Find("gallery/page/controls/filter") == nil {
			t.Fatalf("%s moving focus outside unexpectedly dismissed Popover", suffix)
		}

		// Pressing trigger again dismisses the Popover cleanly without reopening.
		if _, err := a.c.Act(agent.ActParams{Rev: obs.Rev, Target: "gallery/page/controls/pop-trigger", Op: agent.OpActivate}); err != nil {
			t.Fatalf("%s dismiss via trigger: %v", suffix, err)
		}
		obs = a.waitObs(t, func(o agent.ObserveResult) bool {
			return o.Tree.Find("gallery/page/controls/filter") == nil
		})
		obs, _ = a.waitScreenshot(t, "popover-reclosed-"+suffix, 3*time.Second, func(o agent.ObserveResult, img image.Image) (bool, string) {
			if diffs, total := countRectPixelDiffs(img, imgClosed, o.Tree, popInterior, 8); total == 0 || diffs > total/40 {
				return false, fmt.Sprintf("%s reclosed popover region retained pixels vs closed: %d/%d", suffix, diffs, total)
			}
			return true, ""
		})
	}

	checkPopover(false)

	if _, err := a.c.Act(agent.ActParams{Rev: obs.Rev, Target: "gallery/nav/rtl", Op: agent.OpToggle}); err != nil {
		t.Fatalf("toggle rtl: %v", err)
	}
	obs = a.waitObs(t, func(o agent.ObserveResult) bool {
		rtlBox := o.Tree.Find("gallery/nav/rtl")
		return rtlBox != nil && rtlBox.Checked != nil && *rtlBox.Checked
	})

	checkPopover(true)
}

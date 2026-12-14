//go:build linux && !android && (amd64 || arm64)

package ime

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"image"
	"image/png"
	"os"
	"os/exec"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/linuxsong/ambi/agent"
	"github.com/linuxsong/ambi/ui"
)

func TestMain(m *testing.M) {
	if os.Getenv("AMBI_IME_APP") == "1" {
		runApp()
		return
	}
	os.Exit(m.Run())
}

// form is the application under test: two fields, a password field and a
// text area. The password is echoed in a label because secure fields have
// no value in the Agent tree.
type form struct{ a, b, pw, area string }

func (f *form) Render(cx *ui.Cx) ui.Element {
	return ui.Div().ID("ime").Column().Gap(16).Padding(24).
		Child(ui.TextField("a", f.a).OnChange(func(_ *ui.Cx, s string) { f.a = s }).Label("A").Placeholder("Field A")).
		Child(ui.TextField("b", f.b).OnChange(func(_ *ui.Cx, s string) { f.b = s }).Label("B").Placeholder("Field B")).
		Child(ui.TextField("pw", f.pw).OnChange(func(_ *ui.Cx, s string) { f.pw = s }).Secure().Label("Password").Placeholder("Password")).
		Child(ui.TextArea("area", f.area).OnChange(func(_ *ui.Cx, s string) { f.area = s }).Rows(4).Label("Area").Placeholder("Area")).
		Child(ui.Text("pw:" + f.pw).ID("pwcheck"))
}

const appWidth, appHeight = 640, 480

func runApp() {
	err := ui.Run(ui.AppOptions{}, func(app *ui.App) {
		app.SetAgentCapability(ui.Sensitive) // the test clears the password field
		app.OpenWindow(ui.WindowOptions{Title: "ambi IME test", Width: appWidth, Height: appHeight}, &form{})
	})
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

// wait is the timeout for anything involving the input method; the
// container may run under emulation.
const wait = 30 * time.Second

// TestInputMethod drives the app through a real input method selected by
// AMBI_IME_TESTS (fcitx5 or ibus), first with on-the-spot preedit, then
// with AMBI_XIM_STYLE=nothing.
func TestInputMethod(t *testing.T) {
	name := os.Getenv("AMBI_IME_TESTS")
	if name == "" {
		t.Skip("set AMBI_IME_TESTS=fcitx5 or ibus (see scripts/linux/ime-test.sh)")
	}
	x := openX(t)
	im := newIMServer(t, x, name)
	im.start()
	for _, style := range []string{"on-the-spot", "nothing"} {
		t.Run(style, func(t *testing.T) {
			s := launch(t, x, im, style)
			scenarios := []struct {
				name string
				fn   func(*session)
			}{
				{"commit-space", commitSpace},
				{"commit-number", commitNumber},
				{"order", commitOrder},
				{"escape", cancelEscape},
				{"ascii-after-commit", asciiAfterCommit},
				{"fast-typing", fastTyping},
				{"switch-field", switchField},
				{"textarea-enter", textAreaEnter},
				{"candidate-window", candidateWindow},
				{"secure-field", secureField},
				{"im-restart", imRestart},
			}
			for _, sc := range scenarios {
				t.Run(sc.name, func(t *testing.T) {
					s.t = t
					defer s.recover()
					sc.fn(s)
				})
			}
			s.t = t
			s.checkErrors()
		})
	}
}

// trace collects the app's stderr: the X11 input method trace and errors.
type trace struct {
	mu    sync.Mutex
	lines []string
}

func (tr *trace) add(l string) {
	tr.mu.Lock()
	tr.lines = append(tr.lines, l)
	tr.mu.Unlock()
}

func (tr *trace) mark() int {
	tr.mu.Lock()
	defer tr.mu.Unlock()
	return len(tr.lines)
}

func (tr *trace) since(m int) []string {
	tr.mu.Lock()
	defer tr.mu.Unlock()
	return slices.Clone(tr.lines[min(m, len(tr.lines)):])
}

var (
	preeditRE = regexp.MustCompile(`^ambi-x11-ime: preedit window=\d+ text=(".*") caret=(\d+)$`)
	commitRE  = regexp.MustCompile(`^ambi-x11-ime: commit window=\d+ text=(".*")$`)
	spotRE    = regexp.MustCompile(`^ambi-x11-ime: spot window=\d+ x=(-?\d+) y=(-?\d+)\b`)
	icRE      = regexp.MustCompile(`^ambi-x11-ime: ic window=(\d+) style=(\S+)$`)
)

// preedits returns the compositions reported since m.
func (tr *trace) preedits(m int) []string {
	var out []string
	for _, l := range tr.since(m) {
		if g := preeditRE.FindStringSubmatch(l); g != nil {
			s, _ := strconv.Unquote(g[1])
			out = append(out, s)
		}
	}
	return out
}

// commits returns the texts committed by the input method since m.
func (tr *trace) commits(m int) []string {
	var out []string
	for _, l := range tr.since(m) {
		if g := commitRE.FindStringSubmatch(l); g != nil {
			s, _ := strconv.Unquote(g[1])
			out = append(out, s)
		}
	}
	return out
}

// spot returns the last IME spot sent (window pixels).
func (tr *trace) spot() (x, y int32, ok bool) {
	lines := tr.since(0)
	for i := len(lines) - 1; i >= 0; i-- {
		if g := spotRE.FindStringSubmatch(lines[i]); g != nil {
			a, _ := strconv.Atoi(g[1])
			b, _ := strconv.Atoi(g[2])
			return int32(a), int32(b), true
		}
	}
	return 0, 0, false
}

type session struct {
	t     *testing.T
	x     *xconn
	im    *imServer
	style string
	c     *agent.Client
	tr    *trace
	cmd   *exec.Cmd
	win   uint64
	scale float32
	done  chan struct{}
}

// launch starts the app (this test binary) with the input method and
// focuses its window.
func launch(t *testing.T, x *xconn, im *imServer, style string) *session {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(exe)
	cmd.Env = append(os.Environ(), "AMBI_IME_APP=1", "AMBI_AGENT=stdio", "AMBI_X11_IME_TRACE=1",
		"XMODIFIERS=@im="+im.server, "LANG=en_US.UTF-8", "LC_ALL=", "LC_CTYPE=")
	if style == "nothing" {
		cmd.Env = append(cmd.Env, "AMBI_XIM_STYLE=nothing")
	}
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	errPipe, err := cmd.StderrPipe()
	if err != nil {
		t.Fatal(err)
	}
	s := &session{t: t, x: x, im: im, style: style, tr: &trace{}, cmd: cmd, done: make(chan struct{})}
	go func() {
		sc := bufio.NewScanner(errPipe)
		for sc.Scan() {
			s.tr.add(sc.Text())
		}
		close(s.done)
	}()
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		in.Close()
		cmd.Process.Kill()
		cmd.Wait()
		if t.Failed() {
			t.Logf("app stderr:\n%s", strings.Join(s.tr.since(0), "\n"))
		}
		for _, l := range s.tr.since(0) {
			if strings.Contains(l, "ime: stall:") {
				t.Log(l) // the platform had to wake the input method
			}
		}
	})
	s.c = agent.NewClient(out, in)
	hello := make(chan error, 1)
	go func() {
		_, err := s.c.Hello(agent.HelloParams{Client: "ime-test", Capabilities: []string{agent.CapSensitive}})
		hello <- err
	}()
	select {
	case err := <-hello:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * wait):
		t.Fatal("app did not answer hello")
	}
	s.observe()
	var ic []string
	s.waitTrace(0, "input context", func(l string) bool { ic = icRE.FindStringSubmatch(l); return ic != nil })
	s.win, _ = strconv.ParseUint(ic[1], 10, 64)
	if ic[2] != style {
		t.Fatalf("input context style %s, want %s (does the input method offer XIMPreeditCallbacks?)", ic[2], style)
	}
	if !slices.ContainsFunc(s.tr.since(0), func(l string) bool { return strings.Contains(l, "open: preferred=true") }) {
		t.Fatalf("the app did not connect to @im=%s", im.server)
	}
	// Without a window manager, give the window the keyboard focus.
	x.focus(s.win)
	w, _ := x.size(s.win)
	s.scale = float32(w) / appWidth
	s.focusField("a")
	s.ensureEngine("a")
	return s
}

// ensureEngine makes sure the pinyin engine composes in the focused
// field id: IBus without a desktop session enables it only in the focused
// context, and an engine switch can take a moment. It types a probe
// letter: if it lands in the field the engine is off, so the letter is
// deleted and the engine selected again; otherwise the probe composition
// is cancelled.
func (s *session) ensureEngine(id string) {
	s.t.Helper()
	for try := 0; ; try++ {
		before := s.values()[id]
		s.im.activate()
		s.idle()
		time.Sleep(time.Second)
		m := s.tr.mark()
		s.x.typeKeys("n")
		time.Sleep(1500 * time.Millisecond)
		p := s.tr.preedits(m)
		composing := len(p) > 0 && p[len(p)-1] != ""
		if s.values()[id] == before && (composing || s.style != "on-the-spot") {
			s.x.key(keyEscape)
			time.Sleep(time.Second)
			if v := s.values()[id]; v != before {
				s.t.Fatalf("probe: %s changed from %q to %q", id, before, v)
			}
			return
		}
		if try == 3 {
			s.t.Fatalf("the %s pinyin engine does not compose", s.im.name)
		}
		s.x.key(keyBackSpace)
	}
}

// call runs an Agent request; if the app does not answer, its UI thread is
// stuck, so the test dumps the app's goroutines (SIGQUIT) and fails.
func call[T any](s *session, what string, fn func() (T, error)) (T, error) {
	s.t.Helper()
	type result struct {
		v   T
		err error
	}
	ch := make(chan result, 1)
	go func() { v, err := fn(); ch <- result{v, err} }()
	select {
	case r := <-ch:
		return r.v, r.err
	case <-time.After(2 * wait):
	}
	// Native thread states (syscall numbers), then the Go stacks.
	pid := s.cmd.Process.Pid
	if tasks, err := os.ReadDir(fmt.Sprintf("/proc/%d/task", pid)); err == nil {
		for _, task := range tasks {
			sc, _ := os.ReadFile(fmt.Sprintf("/proc/%d/task/%s/syscall", pid, task.Name()))
			s.t.Logf("thread %s: syscall %s", task.Name(), strings.Fields(string(sc) + " ?")[0])
		}
	}
	s.cmd.Process.Signal(syscall.SIGQUIT)
	select {
	case <-s.done:
	case <-time.After(10 * time.Second):
	}
	lines := s.tr.since(0)
	s.t.Fatalf("%s: the app does not answer; its stderr ends with:\n%s", what, strings.Join(lines[max(0, len(lines)-400):], "\n"))
	panic("unreachable")
}

func (s *session) recover() {
	if r := recover(); r != nil {
		s.t.Fatalf("panic: %v", r)
	}
}

// waitTrace waits for a trace line after mark m that matches.
func (s *session) waitTrace(m int, what string, match func(string) bool) {
	s.t.Helper()
	deadline := time.Now().Add(wait)
	for {
		if slices.ContainsFunc(s.tr.since(m), match) {
			return
		}
		select {
		case <-s.done:
			s.t.Fatalf("waiting for %s: the app exited", what)
		default:
		}
		if time.Now().After(deadline) {
			s.t.Fatalf("waiting for %s: timed out; trace since mark:\n%s", what, strings.Join(s.tr.since(m), "\n"))
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// waitPreedit waits until the composition reported last since m is not
// empty (want "") or equals want.
func (s *session) waitPreedit(m int, want string, nonEmpty bool) string {
	s.t.Helper()
	deadline := time.Now().Add(wait)
	for {
		p := s.tr.preedits(m)
		if len(p) > 0 {
			last := p[len(p)-1]
			if (nonEmpty && last != "") || (!nonEmpty && last == want) {
				return last
			}
		}
		if time.Now().After(deadline) {
			s.t.Fatalf("waiting for preedit (want %q, non-empty %v): got %q", want, nonEmpty, p)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// compose types pinyin and, with on-the-spot preedit, waits until the
// composition shows and has settled: the input method may still be
// processing keys after the first update. Otherwise it gives the input
// method time to process the keys.
func (s *session) compose(m int, pinyin string) string {
	s.t.Helper()
	s.x.typeKeys(pinyin)
	if s.style == "on-the-spot" {
		s.waitPreedit(m, "", true)
		n := len(s.tr.preedits(m))
		for deadline := time.Now().Add(wait); ; {
			time.Sleep(800 * time.Millisecond)
			p := s.tr.preedits(m)
			if len(p) == n && p[n-1] != "" {
				return p[n-1]
			}
			if time.Now().After(deadline) {
				s.t.Fatalf("composition did not settle: %q", p)
			}
			n = len(p)
		}
	}
	s.idle()
	time.Sleep(time.Second)
	if p := s.tr.preedits(m); len(p) > 0 {
		s.t.Errorf("preedit reported with XIMPreeditNothing: %q", p)
	}
	return ""
}

func (s *session) idle() {
	call(s, "wait", func() (agent.WaitResult, error) { return s.c.Wait(agent.WaitParams{Idle: true, TimeoutMS: 5000}) })
}

func (s *session) observe() agent.ObserveResult {
	s.t.Helper()
	deadline := time.Now().Add(wait)
	for {
		s.idle()
		obs, err := call(s, "observe", func() (agent.ObserveResult, error) { return s.c.Observe(agent.ObserveParams{}) })
		if err == nil && obs.Frame > 0 {
			return obs
		}
		if time.Now().After(deadline) {
			s.t.Fatalf("no frame was presented (%v)", err)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func (s *session) node(obs agent.ObserveResult, id string) *agent.Node {
	s.t.Helper()
	n := obs.Tree.Find("ime/" + id)
	if n == nil {
		s.t.Fatalf("no element ime/%s", id)
	}
	return n
}

func (s *session) values() map[string]string {
	obs := s.observe()
	return map[string]string{"a": s.node(obs, "a").Value, "b": s.node(obs, "b").Value, "area": s.node(obs, "area").Value,
		"pw": strings.TrimPrefix(s.node(obs, "pwcheck").Label, "pw:")}
}

var fields = []string{"a", "b", "pw", "area"}

// expect waits until the fields hold want (unlisted fields empty), then
// checks they still do a moment later (no late or duplicate commits).
func (s *session) expect(want map[string]string) {
	s.t.Helper()
	for _, k := range fields {
		if _, ok := want[k]; !ok {
			want[k] = ""
		}
	}
	deadline := time.Now().Add(wait)
	var got map[string]string
	for {
		got = s.values()
		if fmt.Sprint(got) == fmt.Sprint(want) {
			break
		}
		if time.Now().After(deadline) {
			s.t.Fatalf("values %q, want %q", got, want)
		}
		time.Sleep(100 * time.Millisecond)
	}
	time.Sleep(time.Second)
	if got = s.values(); fmt.Sprint(got) != fmt.Sprint(want) {
		s.t.Fatalf("values changed afterwards to %q, want %q", got, want)
	}
}

// start clears the fields, focuses id and returns a trace mark. A
// composition left by a failed scenario is cancelled first.
func (s *session) start(id string) int {
	s.t.Helper()
	if p := s.tr.preedits(0); len(p) > 0 && p[len(p)-1] != "" {
		s.x.key(keyEscape)
		s.waitPreedit(0, "", false)
	}
	obs := s.observe()
	v := s.values()
	for _, f := range fields {
		if v[f] != "" {
			res, err := call(s, "set_value", func() (agent.ActResult, error) {
				return s.c.Act(agent.ActParams{Rev: obs.Rev, Target: "ime/" + f, Op: agent.OpSetValue, Value: json.RawMessage(`""`)})
			})
			if err != nil {
				s.t.Fatal(err)
			}
			obs.Rev = res.Rev
		}
	}
	s.focusField(id)
	return s.tr.mark()
}

func (s *session) focusField(id string) {
	s.t.Helper()
	obs := s.observe()
	if _, err := call(s, "focus", func() (agent.ActResult, error) {
		return s.c.Act(agent.ActParams{Rev: obs.Rev, Target: "ime/" + id, Op: agent.OpFocus})
	}); err != nil {
		s.t.Fatalf("focus %s: %v", id, err)
	}
	s.idle()
}

// clickField clicks a field with the pointer, near its right end: the
// candidate window below the previous field may cover its start.
func (s *session) clickField(id string) {
	s.t.Helper()
	b := s.node(s.observe(), id).Bounds
	rx, ry := s.x.toRoot(s.win, int32((b[0]+b[2]-16)*s.scale), int32((b[1]+b[3]/2)*s.scale))
	s.x.click(rx, ry)
}

func (s *session) shot() image.Image {
	s.t.Helper()
	s.idle()
	res, err := call(s, "screenshot", func() (agent.ScreenshotResult, error) { return s.c.Screenshot(agent.ScreenshotParams{}) })
	if err != nil {
		s.t.Fatal(err)
	}
	img, err := png.Decode(bytes.NewReader(res.PNG))
	if err != nil {
		s.t.Fatal(err)
	}
	return img
}

// diff counts the pixels of the field's box that differ between a and b.
func (s *session) diff(id string, a, b image.Image) int {
	bb := s.node(s.observe(), id).Bounds
	r := image.Rect(int(bb[0]*s.scale), int(bb[1]*s.scale), int((bb[0]+bb[2])*s.scale), int((bb[1]+bb[3])*s.scale))
	n := 0
	for y := r.Min.Y; y < r.Max.Y; y++ {
		for x := r.Min.X; x < r.Max.X; x++ {
			r1, g1, b1, _ := a.At(x, y).RGBA()
			r2, g2, b2, _ := b.At(x, y).RGBA()
			if absDiff(r1, r2)+absDiff(g1, g2)+absDiff(b1, b2) > 3*0x2000 {
				n++
			}
		}
	}
	return n
}

func absDiff(a, b uint32) uint32 {
	if a > b {
		return a - b
	}
	return b - a
}

func (s *session) checkErrors() {
	for _, l := range s.tr.since(0) {
		if strings.Contains(l, "X error") || strings.Contains(l, "panic") {
			s.t.Errorf("app stderr: %s", l)
		}
	}
}

func (s *session) expectCommits(m int, want ...string) {
	s.t.Helper()
	if got := s.tr.commits(m); !slices.Equal(got, want) {
		s.t.Errorf("input method commits %q, want %q", got, want)
	}
}

// commitSpace: the composition shows in the field (trace and pixels) and
// space commits the first candidate exactly once.
func commitSpace(s *session) {
	m := s.start("a")
	before := s.shot()
	pre := s.compose(m, "nihao")
	if s.style == "on-the-spot" {
		if d := s.diff("a", before, s.shot()); d < 100 {
			s.t.Errorf("composition %q is not drawn in the field (%d pixels changed)", pre, d)
		}
		if v := s.values()["a"]; v != "" {
			s.t.Errorf("bound value %q while composing", v)
		}
	}
	s.x.key(' ')
	s.expect(map[string]string{"a": "你好"})
	s.expectCommits(m, "你好")
	if p := s.tr.preedits(m); len(p) > 0 && p[len(p)-1] != "" {
		s.t.Errorf("composition not cleared after commit: %q", p)
	}
}

// commitNumber selects the first candidate with 1.
func commitNumber(s *session) {
	m := s.start("a")
	s.compose(m, "nihao")
	s.x.key('1')
	s.expect(map[string]string{"a": "你好"})
	s.expectCommits(m, "你好")
}

// commitOrder types two words without waiting: the commits land in order.
func commitOrder(s *session) {
	m := s.start("a")
	s.x.typeKeys("nihao shijie ")
	s.expect(map[string]string{"a": "你好世界"})
	s.expectCommits(m, "你好", "世界")
}

// cancelEscape: Escape drops the composition without committing.
func cancelEscape(s *session) {
	m := s.start("a")
	s.compose(m, "nihao")
	s.x.key(keyEscape)
	if s.style == "on-the-spot" {
		s.waitPreedit(m, "", false)
	}
	s.expect(map[string]string{})
	s.expectCommits(m)
	// The field is usable afterwards.
	s.x.typeKeys("nihao ")
	s.expect(map[string]string{"a": "你好"})
}

// asciiAfterCommit commits and immediately switches the engine to direct
// input and types Latin letters: they follow the commit, in order.
func asciiAfterCommit(s *session) {
	s.start("a")
	s.x.typeKeys("nihao ")
	s.im.toggle()
	s.x.typeKeys("abc")
	s.expect(map[string]string{"a": "你好abc"})
	s.im.toggle()
	s.x.typeKeys("nihao ")
	s.expect(map[string]string{"a": "你好abc你好"})
}

// fastTyping types without pauses, in direct mode and in pinyin: the
// text arrives in order.
func fastTyping(s *session) {
	s.start("a")
	s.im.toggle()
	const latin = "abcdefghijklmnopqrstuvwxyz"
	s.x.typeFast(latin)
	s.expect(map[string]string{"a": latin})
	s.im.toggle()
	s.x.typeFast("nihao shijie nihao ")
	s.expect(map[string]string{"a": latin + "你好世界你好"})
}

// switchField clicks another field while composing: the composition is
// dropped and nothing leaks into either field.
func switchField(s *session) {
	m := s.start("a")
	s.compose(m, "nihao")
	s.clickField("b")
	deadline := time.Now().Add(wait)
	for !s.node(s.observe(), "b").Focused {
		if time.Now().After(deadline) {
			s.t.Fatal("click did not focus field b")
		}
		time.Sleep(100 * time.Millisecond)
	}
	if s.style == "on-the-spot" {
		s.waitPreedit(m, "", false)
	}
	s.expect(map[string]string{})
	s.expectCommits(m)
	m = s.tr.mark()
	s.x.typeKeys("nihao ")
	s.expect(map[string]string{"b": "你好"})
	s.expectCommits(m, "你好")
}

// textAreaEnter: Enter during composition goes to the input method (it
// commits the letters, no newline); Enter afterwards adds a line.
func textAreaEnter(s *session) {
	m := s.start("area")
	s.compose(m, "nihao")
	s.x.key(keyReturn)
	s.expect(map[string]string{"area": "nihao"})
	s.expectCommits(m, "nihao")
	s.x.key(keyReturn)
	s.x.typeKeys("nihao ")
	s.expect(map[string]string{"area": "nihao\n你好"})
}

// candidateWindow: the input method's candidate window opens near the
// caret, in each field.
func candidateWindow(s *session) {
	for _, id := range []string{"a", "area"} {
		m := s.start(id)
		s.compose(m, "nihao")
		sx, sy, _ := s.tr.spot()
		rx, ry := s.x.toRoot(s.win, sx, sy)
		var pops []rect
		deadline := time.Now().Add(wait)
		for {
			pops = s.x.popups(s.win)
			if slices.ContainsFunc(pops, func(r rect) bool { return near(r, rx, ry) }) {
				break
			}
			if time.Now().After(deadline) {
				s.t.Errorf("%s: no candidate window near the spot (%d,%d); popups %+v", id, rx, ry, pops)
				break
			}
			time.Sleep(100 * time.Millisecond)
		}
		s.t.Logf("%s: spot (%d,%d), popups %+v", id, rx, ry, pops)
		s.x.key(keyEscape)
		s.expect(map[string]string{})
	}
}

// near reports whether a candidate window r is placed at the spot: its
// left edge close to it and its top just below.
func near(r rect, x, y int32) bool {
	return r.X >= x-48 && r.X <= x+48 && r.Y >= y-24 && r.Y <= y+48
}

// secureField types pinyin into the password field: the input method is
// not involved (no composition, commit or candidate window) and the letters
// go in as typed. The trace does not show them. Afterwards a normal field
// composes again.
func secureField(s *session) {
	m := s.start("pw")
	s.x.typeKeys("nihao ")
	s.expect(map[string]string{"pw": "nihao "})
	if p := s.tr.preedits(m); len(p) > 0 {
		s.t.Errorf("composition in the password field: %q", p)
	}
	s.expectCommits(m)
	if pops := s.x.popups(s.win); len(pops) > 0 {
		s.t.Errorf("input method windows shown while typing a password: %+v", pops)
	}
	for _, l := range s.tr.since(m) {
		if strings.Contains(l, `key="`) {
			s.t.Errorf("trace shows a password key: %s", l)
		}
	}
	s.focusField("a")
	s.compose(s.tr.mark(), "nihao")
	s.x.key(' ')
	s.expect(map[string]string{"pw": "nihao ", "a": "你好"})
}

// imRestart stops the input method while composing in a focused field and
// starts it again: the composition is dropped, typing falls back to plain
// keys, and the restarted input method is used again.
func imRestart(s *session) {
	m := s.start("a")
	s.compose(m, "nihao")
	s.im.stop()
	s.waitTrace(m, "input method lost", func(l string) bool { return strings.HasSuffix(l, "ime: lost") })
	if s.style == "on-the-spot" {
		s.waitPreedit(m, "", false)
	}
	s.expect(map[string]string{})
	s.x.typeKeys("abc")
	s.expect(map[string]string{"a": "abc"})
	// Not stuck composing: focus can move programmatically.
	s.focusField("b")
	s.focusField("a")
	m = s.tr.mark()
	s.im.start()
	s.waitTrace(m, "reconnect", func(l string) bool { return strings.Contains(l, "open: preferred=true") })
	s.waitTrace(m, "new input context", func(l string) bool { return icRE.MatchString(l) })
	s.ensureEngine("a")
	s.x.typeKeys("nihao ")
	s.expect(map[string]string{"a": "abc你好"})
}

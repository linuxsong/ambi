package e2e

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/linuxsong/ambi/agent"
	"github.com/linuxsong/ambi/internal/inputinject"
)

// The driven loads (scroll-list, scroll-log, hover-tree, focus-form,
// textedit, discrete; D1172-D1175) stand still until the test moves them with platform input. A run
// prints these driver phases around the load's own:
//
//	warmup       one pass of the sequence before measuring
//	measure      the sequence repeats for AMBI_LOAD_DURATION
//	measure-end  the test invokes load.finish; the load prints idle and
//	             quits after its idle tail
//
// The tests skip where the platform cannot inject input (D1170).

// drivenPass is one pass of a driven load's input sequence.
type drivenPass func(t *testing.T, r *loadRun, d *inputinject.Driver, pass int)

// driveLoad runs the named driven load: it opens the injector, runs prepare
// once, warms up with one pass, measures passes for the load duration, then
// finishes the load and checks what it recorded. It returns the runner's
// output and the finished run.
func driveLoad(t *testing.T, name string, prepare func(*testing.T, *loadRun, *inputinject.Driver), pass drivenPass) (string, *loadRun) {
	t.Helper()
	duration := loadDuration(t)
	r := startLoad(t, name, true)
	r.presented(t)
	d := r.app.injector(t)
	if prepare != nil {
		prepare(t, r, d)
	}
	r.phase("warmup")
	pass(t, r, d, 0)
	r.phase("measure")
	start := time.Now()
	n := 1
	for ; n == 1 || time.Since(start) < duration; n++ {
		pass(t, r, d, n)
	}
	r.phase("measure-end")
	if _, err := r.app.c.Invoke(agent.InvokeParams{Action: "load.finish"}); err != nil {
		t.Fatalf("%s: load.finish: %v", name, err)
	}
	out := r.wait(t, time.Minute)
	r.checkPhases(t, "warmup", "measure", "measure-end", "idle", "done")
	if frames := r.measuredFrames(t); frames < 10 {
		t.Fatalf("%s: %d frames in %d passes of the measured interval, want at least 10", name, frames, n-1)
	}
	return out, r
}

// measuredFrames counts the frames frames.csv records between the measure
// and measure-end phases.
func (r *loadRun) measuredFrames(t *testing.T) int {
	t.Helper()
	return r.framesBetween(t, r.phaseAt(t, "measure"), r.phaseAt(t, "measure-end"))
}

// framesBetween counts the frames frames.csv records from one time to
// another.
func (r *loadRun) framesBetween(t *testing.T, from, to time.Time) int {
	t.Helper()
	session := r.session(t)
	info, err := os.ReadFile(filepath.Join(session, "run.txt"))
	if err != nil {
		t.Fatal(err)
	}
	var start time.Time
	for line := range strings.Lines(string(info)) {
		if v, ok := strings.CutPrefix(strings.TrimSpace(line), "start="); ok {
			if start, err = time.Parse(time.RFC3339Nano, v); err != nil {
				t.Fatalf("run.txt start: %v", err)
			}
		}
	}
	if start.IsZero() {
		t.Fatal("run.txt has no start")
	}
	ms := func(at time.Time) float64 { return float64(at.Sub(start)) / float64(time.Millisecond) }
	lo, hi := ms(from), ms(to)
	frames, err := os.ReadFile(filepath.Join(session, "frames.csv"))
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for i, line := range strings.Split(string(frames), "\n") {
		if i == 0 || line == "" {
			continue
		}
		field, _, _ := strings.Cut(line, ",")
		if v, err := strconv.ParseFloat(field, 64); err == nil && v >= lo && v < hi {
			n++
		}
	}
	return n
}

// phaseAt returns when the driver entered the named phase.
func (r *loadRun) phaseAt(t *testing.T, name string) time.Time {
	t.Helper()
	r.mu.Lock()
	phases, err := os.ReadFile(r.phases.Name())
	r.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	for line := range strings.Lines(string(phases)) {
		_, rest, ok := strings.Cut(strings.TrimSpace(line), ": phase="+name+" at=")
		if !ok {
			continue
		}
		at, err := time.Parse(time.RFC3339Nano, rest)
		if err != nil {
			t.Fatalf("phases.txt: %v", err)
		}
		return at
	}
	t.Fatalf("phases.txt has no %s phase", name)
	return time.Time{}
}

// node returns the element id of the run's current Agent tree.
func (r *loadRun) node(t *testing.T, id string) *agent.Node {
	t.Helper()
	n := r.app.observe(t).Tree.Find(id)
	if n == nil {
		t.Fatalf("%s: no element %s", r.name, id)
	}
	return n
}

// scroller scrolls the content under a point the way the platform's
// devices do: precise touchpad gestures where the injector supports them
// (macOS), wheel notches elsewhere.
type scroller struct {
	d    *inputinject.Driver
	x, y float32
}

const (
	gestureSteps = 120                  // touchpad changes per gesture
	gestureGap   = 8 * time.Millisecond // between touchpad changes
	gestureStep  = 20                   // logical units per touchpad change
	wheelNotches = 20                   // wheel notches per gesture
	wheelGap     = 50 * time.Millisecond
)

// gesture scrolls the content down (dir 1) or up (dir -1) for about a
// second: a touchpad gesture of gestureSteps changes, or wheelNotches
// notches.
func (s scroller) gesture(t *testing.T, dir int) {
	t.Helper()
	if runtime.GOOS != "darwin" {
		for range wheelNotches {
			mustInject(t, s.d.Wheel(s.x, s.y, 0, dir))
			time.Sleep(wheelGap)
		}
		return
	}
	dy := float32(dir * gestureStep)
	mustInject(t, s.d.Scroll(s.x, s.y, 0, 0, inputinject.PhaseBegin))
	for range gestureSteps {
		mustInject(t, s.d.Scroll(s.x, s.y, 0, dy, inputinject.PhaseChange))
		time.Sleep(gestureGap)
	}
	mustInject(t, s.d.Scroll(s.x, s.y, 0, 0, inputinject.PhaseEnd))
}

// TestLoadScrollList scrolls the 100,000-row file list (D1172): each pass
// jumps to a row through the scroll.jump action, then scrolls down and back
// up under a still pointer. Each pass checks that the scrolling moved the
// list's first visible row.
func TestLoadScrollList(t *testing.T) {
	out := driveScroll(t, "scroll-list", 100_000)
	if !strings.Contains(out, "scroll-list: 100000 rows") {
		t.Fatalf("scroll-list printed no summary:\n%s", out)
	}
}

// TestLoadScrollLog scrolls the 1,000,000-line log (D1172) like
// TestLoadScrollList.
func TestLoadScrollLog(t *testing.T) {
	out := driveScroll(t, "scroll-log", 1_000_000)
	if !strings.Contains(out, "scroll-log: 1000000 rows") {
		t.Fatalf("scroll-log printed no summary:\n%s", out)
	}
}

// driveScroll runs a scrolling load. The pointer rests over the list, as a
// user's does, so rows under it highlight as they scroll by; on macOS that
// moves the real cursor (needCursor).
func driveScroll(t *testing.T, name string, rows int) string {
	needCursor(t)
	var s scroller
	prepare := func(t *testing.T, r *loadRun, d *inputinject.Driver) {
		s.d = d
		s.x, s.y = center(r.node(t, "list"))
		mustInject(t, d.Move(s.x, s.y))
	}
	out, _ := driveLoad(t, name, prepare, func(t *testing.T, r *loadRun, d *inputinject.Driver, pass int) {
		// A fixed spread of rows, the same in every run.
		row := (pass*7919 + 13) * 37 % rows
		arg, _ := json.Marshal(row)
		if _, err := r.app.c.Invoke(agent.InvokeParams{Action: "scroll.jump", Arg: arg}); err != nil {
			t.Fatalf("%s: scroll.jump %d: %v", name, row, err)
		}
		s.gesture(t, 1)
		down := r.firstRow(t)
		s.gesture(t, -1)
		// The gestures scroll by the same distance, so the list ends where
		// it was after the jump unless input was lost; the two positions
		// differ even when the jump reached either end of the list.
		if up := r.firstRow(t); up == down {
			t.Fatalf("%s: pass %d: the list's first visible row is %s after scrolling down and back up", name, pass, up)
		}
	})
	return out
}

// firstRow returns the ID of the list's first row in view in the frame on
// screen. It does not wait for the window to settle, so it leaves the
// measured interval's timing alone.
func (r *loadRun) firstRow(t *testing.T) string {
	t.Helper()
	obs, err := r.app.c.Observe(agent.ObserveParams{})
	if err != nil {
		t.Fatalf("%s: observe: %v", r.name, err)
	}
	list := obs.Tree.Find("list")
	if list == nil {
		t.Fatalf("%s: no element list", r.name)
	}
	for _, c := range list.Children {
		if c.Role == "row" && c.Bounds[1]+c.Bounds[3] > list.Bounds[1] {
			return c.ID
		}
	}
	t.Fatalf("%s: the list shows no rows", r.name)
	return ""
}

// The hover check counts the frames of a window of each sweep, from
// hoverFrom to hoverTo after it starts. The previous pass's gesture can
// still be scrolling at the start, and its scroll bar starts fading
// scrollbarIdle (800 ms) after the last scroll, so only hover changes draw
// frames in the window.
const (
	hoverFrom   = 300 * time.Millisecond
	hoverTo     = 700 * time.Millisecond
	hoverFrames = 3 // the window crosses about 12 rows
)

// TestLoadHoverTree sweeps the pointer over the 3000-row tree (D1173), then
// scrolls it under the still pointer, so hover follows the content. On
// macOS the sweep moves the real cursor (needCursor). Each pass checks that
// its sweep changed the hovered row: frames.csv must have frames from the
// sweep.
func TestLoadHoverTree(t *testing.T) {
	needCursor(t)
	var s scroller
	var top, bottom float32
	var sweeps []time.Time
	prepare := func(t *testing.T, r *loadRun, d *inputinject.Driver) {
		s.d = d
		tree := r.node(t, "tree")
		s.x, s.y = center(tree)
		top, bottom = tree.Bounds[1]+4, tree.Bounds[1]+tree.Bounds[3]-4
	}
	out, r := driveLoad(t, "hover-tree", prepare, func(t *testing.T, r *loadRun, d *inputinject.Driver, pass int) {
		sweeps = append(sweeps, time.Now())
		// About 750 logical units a second, a brisk hand movement.
		for y := top; y < bottom; y += 6 {
			mustInject(t, d.Move(s.x, y))
			time.Sleep(gestureGap)
		}
		if took := time.Since(sweeps[len(sweeps)-1]); took < hoverTo {
			t.Fatalf("hover-tree: a sweep took %v, shorter than the hover check's window", took)
		}
		dir := 1
		if pass%4 >= 2 {
			dir = -1
		}
		s.gesture(t, dir)
	})
	if !strings.Contains(out, "hover-tree: 3000 rows") {
		t.Fatalf("hover-tree printed no summary:\n%s", out)
	}
	for pass, at := range sweeps {
		if n := r.framesBetween(t, at.Add(hoverFrom), at.Add(hoverTo)); n < hoverFrames {
			t.Errorf("hover-tree: pass %d: %d frames %v-%v into the sweep, want at least %d", pass, n, hoverFrom, hoverTo, hoverFrames)
		}
	}
}

// TestLoadFocusForm tabs through the 40 stops of the settings form (D1173)
// and back with Shift+Tab, a key every 33 ms, which scrolls the form to
// reveal each stop.
func TestLoadFocusForm(t *testing.T) {
	prepare := func(t *testing.T, r *loadRun, d *inputinject.Driver) {
		mustInject(t, d.Activate())
		d.SetKeyGap(33 * time.Millisecond)
		mustInject(t, d.Key(inputinject.KeyTab, 0))
		if focus := r.app.observe(t).Focus; focus != "form/name" {
			t.Fatalf("focus-form: Tab focused %q, want form/name", focus)
		}
	}
	out, _ := driveLoad(t, "focus-form", prepare, func(t *testing.T, r *loadRun, d *inputinject.Driver, pass int) {
		for range 39 {
			mustInject(t, d.Key(inputinject.KeyTab, 0))
		}
		if pass == 0 {
			if focus := r.app.observe(t).Focus; focus != "form/button-3" {
				t.Fatalf("focus-form: 39 Tabs focused %q, want form/button-3", focus)
			}
		}
		for range 39 {
			mustInject(t, d.Key(inputinject.KeyTab, inputinject.ModShift))
		}
	})
	if !strings.Contains(out, "focus-form: 40 tab stops") {
		t.Fatalf("focus-form printed no summary:\n%s", out)
	}
}

// TestLoadTextEdit edits the 5000-line document (D1174) key by key. Each
// pass moves the caret 20 lines further down, types a sentence at the end
// of the line, selects and deletes its last ten characters, then selects
// three lines and deletes them. Caret and selection keys come every 33 ms,
// as key repeat does; characters every 80 ms, as a fast typist's.
func TestLoadTextEdit(t *testing.T) {
	const sentence = "The quick brown fox jumps over a lazy dog."
	lineStart, lineEnd := inputinject.KeyHome, inputinject.KeyEnd
	var lineMods inputinject.Mods
	if runtime.GOOS == "darwin" {
		// Home and End scroll a macOS text view without moving its caret.
		lineStart, lineEnd, lineMods = inputinject.KeyLeft, inputinject.KeyRight, inputinject.ModMeta
	}
	keys := func(t *testing.T, d *inputinject.Driver, k inputinject.Key, mods inputinject.Mods, n int) {
		for range n {
			mustInject(t, d.Key(k, mods))
		}
	}
	prepare := func(t *testing.T, r *loadRun, d *inputinject.Driver) {
		mustInject(t, d.Activate())
		doc := r.node(t, "doc")
		mustInject(t, d.Click(doc.Bounds[0]+doc.Bounds[2]/2, doc.Bounds[1]+24, inputinject.ButtonLeft))
		time.Sleep(300 * time.Millisecond)
		if focus := r.app.observe(t).Focus; focus != "doc" {
			t.Fatalf("textedit: clicking the document focused %q, want doc", focus)
		}
	}
	passes := 0
	out, _ := driveLoad(t, "textedit", prepare, func(t *testing.T, r *loadRun, d *inputinject.Driver, pass int) {
		passes++
		d.SetKeyGap(33 * time.Millisecond)
		keys(t, d, inputinject.KeyDown, 0, 20)
		keys(t, d, lineEnd, lineMods, 1)
		d.SetKeyGap(80 * time.Millisecond)
		mustInject(t, d.Text(sentence))
		d.SetKeyGap(33 * time.Millisecond)
		keys(t, d, inputinject.KeyLeft, inputinject.ModShift, 10)
		keys(t, d, inputinject.KeyBackspace, 0, 1)
		if pass == 0 {
			// An input method could take the characters; check they arrived.
			if v := r.node(t, "doc").Value; !strings.Contains(v, sentence[:len(sentence)-10]) || strings.Contains(v, sentence) {
				t.Fatal("textedit: the typed sentence is not in the document, less its last ten characters")
			}
		}
		keys(t, d, lineStart, lineMods, 1)
		keys(t, d, inputinject.KeyDown, inputinject.ModShift, 3)
		keys(t, d, inputinject.KeyBackspace, 0, 1)
	})
	// A pass changes the text once a character and once a deletion.
	edits := fmt.Sprintf(", %d edits", passes*(len(sentence)+2))
	if !strings.Contains(out, "textedit: 5000 lines, ") || !strings.Contains(out, edits) {
		t.Fatalf("textedit printed no summary with%s in %d passes:\n%s", edits, passes, out)
	}
}

// TestLoadDiscrete operates the menu, dialog and dropdown panel (D1175) with
// discrete clicks and keys 350 ms apart, longer than their motion, so each
// input's effect settles before the next. A pass is 14 inputs: pick a menu
// item; open the menu and close it with Escape; open the dialog and confirm
// it with Enter, cancel it with Escape and confirm it with a click; choose a
// dropdown option; open the dropdown and close it with Escape. The warm-up
// pass finds the positions of every menu item and shown option, which the
// measured passes reuse without reading the Agent tree.
func TestLoadDiscrete(t *testing.T) {
	const gap = 350 * time.Millisecond
	const menuItems = 10   // discrete.MenuItems
	const shownOptions = 8 // options the dropdown shows without scrolling
	at := map[string][2]float32{}
	warm := true
	pos := func(t *testing.T, r *loadRun, id string) (float32, float32) {
		p, ok := at[id]
		if !ok {
			if !warm {
				// Reading the tree here would land in the measured window.
				t.Fatalf("discrete: %s was not found in the warm-up pass", id)
			}
			p[0], p[1] = center(r.node(t, id))
			at[id] = p
		}
		return p[0], p[1]
	}
	click := func(t *testing.T, r *loadRun, d *inputinject.Driver, id string) {
		x, y := pos(t, r, id)
		mustInject(t, d.Click(x, y, inputinject.ButtonLeft))
		time.Sleep(gap)
	}
	key := func(t *testing.T, d *inputinject.Driver, k inputinject.Key) {
		mustInject(t, d.Key(k, 0))
		time.Sleep(gap)
	}
	prepare := func(t *testing.T, r *loadRun, d *inputinject.Driver) {
		mustInject(t, d.Activate())
		for _, id := range []string{"menu", "open-dialog", "select"} {
			pos(t, r, id)
		}
	}
	passes := 0
	out, _ := driveLoad(t, "discrete", prepare, func(t *testing.T, r *loadRun, d *inputinject.Driver, pass int) {
		passes++
		warm = pass == 0
		check := func(what, id string, open bool) {
			if pass == 0 && (r.app.observe(t).Tree.Find(id) != nil) != open {
				t.Fatalf("discrete: %s: %s open is %v, want %v", what, id, !open, open)
			}
		}
		click(t, r, d, "menu")
		if warm {
			for i := range menuItems {
				pos(t, r, fmt.Sprintf("menu/menu/item%d", i))
			}
		}
		click(t, r, d, fmt.Sprintf("menu/menu/item%d", pass%menuItems))
		check("picking a menu item", "menu/menu", false)
		click(t, r, d, "menu")
		check("opening the menu", "menu/menu", true)
		key(t, d, inputinject.KeyEscape)
		check("Escape in the menu", "menu/menu", false)

		click(t, r, d, "open-dialog")
		if pass == 0 {
			if focus := r.app.observe(t).Focus; focus != "dialog/body/name" {
				t.Fatalf("discrete: the dialog focused %q, want dialog/body/name", focus)
			}
		}
		key(t, d, inputinject.KeyReturn)
		check("Enter in the dialog", "dialog", false)
		click(t, r, d, "open-dialog")
		key(t, d, inputinject.KeyEscape)
		check("Escape in the dialog", "dialog", false)
		click(t, r, d, "open-dialog")
		click(t, r, d, "dialog/confirm")
		check("clicking Rename", "dialog", false)

		click(t, r, d, "select")
		optID := ""
		if opts := r.app.observe(t).Tree.Find("select/options"); opts != nil && len(opts.Children) >= shownOptions {
			if warm {
				// The panel opens below the field, unscrolled, wherever the
				// chosen option is.
				for i := range shownOptions {
					pos(t, r, opts.Children[i].ID)
				}
			}
			optID = opts.Children[(pass+1)%shownOptions].ID
		} else {
			t.Fatalf("discrete: select/options missing on pass %d", pass)
		}
		click(t, r, d, optID)
		check("choosing an option", "select/options", false)
		click(t, r, d, "select")
		check("opening the dropdown", "select/options", true)
		key(t, d, inputinject.KeyEscape)
		check("Escape in the dropdown", "select/options", false)
	})
	want := fmt.Sprintf("discrete: 100 rows, %d menu picks, %d dialogs confirmed, %d cancelled, %d options chosen",
		passes, 2*passes, passes, passes)
	if !strings.Contains(out, want) {
		t.Fatalf("discrete printed no summary %q:\n%s", want, out)
	}
}

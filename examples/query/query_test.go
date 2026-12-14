package main

import (
	"context"
	"encoding/json"
	"errors"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/linuxsong/ambi/agent"
	"github.com/linuxsong/ambi/ui"
)

// Headless end-to-end tests for the acceptance list of D053.

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// open shows a Query in a headless window. Errors the app reports (such as
// invalid decorations or completion ranges) fail the test.
func open(t *testing.T, opts ui.HeadlessOptions) (*Query, *ui.Headless) {
	t.Helper()
	q := NewQuery()
	if opts.Width == 0 {
		opts.Width, opts.Height = 900, 520
	}
	w := ui.NewHeadless(q, opts)
	t.Cleanup(w.Close)
	t.Cleanup(func() {
		for _, err := range w.Errors() {
			t.Error(err)
		}
	})
	return q, w
}

// completions returns the labels of the completion rows and the index of
// the selected one (-1 when none); labels is nil while the list is closed.
func completions(w *ui.Headless) (labels []string, selected int) {
	list := w.Find("query/completions")
	if list == nil {
		return nil, -1
	}
	labels, selected = []string{}, -1
	list.Walk(func(n *ui.SemNode) {
		if n.Role == "row" {
			if n.Selected {
				selected = len(labels)
			}
			labels = append(labels, n.Label)
		}
	})
	return labels, selected
}

func wantList(t *testing.T, w *ui.Headless, want ...string) {
	t.Helper()
	if got, _ := completions(w); !slices.Equal(got, want) {
		t.Fatalf("completions %q, want %q", got, want)
	}
}

func wantClosed(t *testing.T, w *ui.Headless, when string) {
	t.Helper()
	if got, _ := completions(w); got != nil {
		t.Fatalf("%s: list open with %q", when, got)
	}
}

func wantText(t *testing.T, w *ui.Headless, text string, caret int) {
	t.Helper()
	if got, c, _ := w.FieldText("query"); got != text || c != caret {
		t.Fatalf("editor %q caret %d, want %q caret %d", got, c, text, caret)
	}
}

// accept selects the row labelled label with Down and accepts it with Enter.
func accept(t *testing.T, w *ui.Headless, label string) {
	t.Helper()
	for range 40 {
		labels, sel := completions(w)
		if labels == nil {
			t.Fatalf("list closed before %q was selected", label)
		}
		if sel >= 0 && labels[sel] == label {
			must(t, w.Press("enter"))
			return
		}
		must(t, w.Press("down"))
	}
	t.Fatalf("could not select %q", label)
}

// blockingServer replaces the value server with one that reports each
// request on started and answers only when released, ignoring
// cancellation (as a server that cannot be stopped would).
func blockingServer(w *ui.Headless, q *Query, block func(prefix string) bool) (started chan string, release chan struct{}) {
	started, release = make(chan string, 16), make(chan struct{}, 16)
	w.Run(func(*ui.App) {
		q.debounce = 0
		q.values = func(_ context.Context, field, prefix string) []string {
			started <- prefix
			if block(prefix) {
				<-release
			}
			return filterValues(field, prefix)
		}
	})
	return started, release
}

func waitStarted(t *testing.T, started <-chan string, prefix string) {
	t.Helper()
	select {
	case p := <-started:
		if p != prefix {
			t.Fatalf("server asked for %q, want %q", p, prefix)
		}
	case <-time.After(5 * time.Second):
		t.Fatalf("server not asked for %q", prefix)
	}
}

var levels = []string{`"info"`, `"warn"`, `"error"`, `"debug"`}

// An empty editor gaining focus offers the history; a non-empty one does not.
func TestFocusShowsHistory(t *testing.T) {
	_, w := open(t, ui.HeadlessOptions{})
	must(t, w.Click("query"))
	labels, sel := completions(w)
	if len(labels) < 5 || !slices.Equal(labels[:5], sampleHistory[:5]) || sel != -1 {
		t.Fatalf("on focus: %q, selected %d", labels, sel)
	}
	w.Type(`level:"error" `)
	w.Focus("theme")
	wantClosed(t, w, "after leaving the editor")
	must(t, w.Click("query"))
	wantClosed(t, w, "focusing a non-empty editor")
}

// Typing opens the list; Down+Enter accepts and puts the caret after the
// insertion; Retrigger continues with the field's values, then with
// AND/OR/NOT; accepting "AND " opens the list again, now with fields.
func TestAcceptChain(t *testing.T) {
	_, w := open(t, ui.HeadlessOptions{})
	must(t, w.Click("query"))
	w.Type("meth")
	wantList(t, w, "method")
	must(t, w.Press("down"))
	if _, sel := completions(w); sel != 0 {
		t.Fatalf("Down selected %d", sel)
	}
	must(t, w.Press("enter"))
	wantText(t, w, "method:", 7)
	w.Settle() // the server answers with the values of method
	wantList(t, w, `"GET"`, `"POST"`, `"PUT"`, `"DELETE"`)
	accept(t, w, `"POST"`)
	wantText(t, w, `method:"POST" `, 14)
	if labels, sel := completions(w); len(labels) == 0 || labels[0] != "AND" || sel != -1 {
		t.Fatalf("after a value: %q, selected %d", labels, sel)
	}
	accept(t, w, "AND")
	wantText(t, w, `method:"POST" AND `, 18)
	if labels, _ := completions(w); len(labels) < 4 || !slices.Equal(labels[:4], []string{"level", "service", "path", "method"}) {
		t.Fatalf("after AND: %q", labels)
	}
}

// With no row selected Enter submits instead of inserting a newline;
// Escape closes only the list; Ctrl-Space opens it again.
func TestEnterAndEscape(t *testing.T) {
	q, w := open(t, ui.HeadlessOptions{})
	must(t, w.Click("query"))
	w.Type("service:payment ")
	if labels, sel := completions(w); len(labels) == 0 || sel != -1 {
		t.Fatalf("list %q, selected %d", labels, sel)
	}
	must(t, w.Press("escape"))
	wantClosed(t, w, "after Escape")
	wantText(t, w, "service:payment ", 16)
	if w.Focused() != "query" || w.Find("submitted") != nil {
		t.Fatalf("Escape did more than close the list: focus %q", w.Focused())
	}
	must(t, w.Press("ctrl-space"))
	if labels, _ := completions(w); len(labels) == 0 {
		t.Fatal("Ctrl-Space did not open the list")
	}
	must(t, w.Press("enter"))
	wantText(t, w, "service:payment ", 16)
	wantClosed(t, w, "after submitting")
	if n := w.Find("submitted"); n == nil || n.Label != "service:payment" {
		t.Fatalf("submitted %+v", n)
	}
	var history []string
	w.Run(func(*ui.App) { history = slices.Clone(q.src.history) })
	if history[0] != "service:payment" || len(history) != len(sampleHistory)+1 {
		t.Fatalf("history after submitting: %q", history)
	}
}

// A history item replaces the whole text, not just the word at the caret.
func TestHistoryReplacesWholeText(t *testing.T) {
	_, w := open(t, ui.HeadlessOptions{})
	must(t, w.Click("query"))
	w.Type("error AND")
	if labels, _ := completions(w); len(labels) < 2 || labels[0] != sampleHistory[0] || labels[1] != sampleHistory[1] {
		t.Fatalf("history rows %q", labels)
	}
	accept(t, w, sampleHistory[1])
	wantText(t, w, sampleHistory[1], len(sampleHistory[1]))
	wantClosed(t, w, "after accepting history")
}

// Values arrive from the server after Settle; when typing fast only the
// last request reaches the server and only its answer is shown.
func TestValuesAsync(t *testing.T) {
	q, w := open(t, ui.HeadlessOptions{})
	var mu sync.Mutex
	var asked []string
	w.Run(func(*ui.App) {
		q.values = func(ctx context.Context, field, prefix string) []string {
			mu.Lock()
			asked = append(asked, field+":"+prefix)
			mu.Unlock()
			return fetchValues(ctx, field, prefix)
		}
	})
	must(t, w.Click("query"))
	w.Type("level:")
	if labels, _ := completions(w); slices.Contains(labels, `"info"`) {
		t.Fatalf("values before the server answered: %q", labels)
	}
	w.Settle()
	wantList(t, w, levels...)
	for _, s := range []string{"e", "r", "r"} {
		w.Type(s)
	}
	w.Settle()
	wantList(t, w, `"error"`)
	mu.Lock()
	got := slices.Clone(asked)
	mu.Unlock()
	if !slices.Equal(got, []string{"level:", "level:err"}) {
		t.Fatalf("server asked for %q", got)
	}
	accept(t, w, `"error"`)
	wantText(t, w, `level:"error" `, 14)
}

// Settle no longer tracks canceled tasks. After releasing a late reply,
// synctest.Wait waits for both the worker and the headless UI queue to drain.
// The answer to a superseded request is dropped even when it comes last.
func TestLateValuesDropped(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		q, w := open(t, ui.HeadlessOptions{})
		started, release := blockingServer(w, q, func(prefix string) bool { return prefix == "w" })
		defer close(release)
		must(t, w.Click("query"))
		w.Type("level:w")
		waitStarted(t, started, "w")
		must(t, w.Press("backspace")) // a new request, answered at once
		waitStarted(t, started, "")
		w.Settle()
		wantList(t, w, levels...)
		release <- struct{}{}
		synctest.Wait()
		wantList(t, w, levels...)
	})
}

// Submitting or leaving the editor while values are on their way never
// opens the list afterwards.
func TestNoListAfterSubmitOrBlur(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		q, w := open(t, ui.HeadlessOptions{})
		must(t, w.Click("query"))
		w.Type("level:") // submitted during the debounce
		must(t, w.Press("enter"))
		w.Settle()
		wantClosed(t, w, "after submitting during the debounce")

		started, release := blockingServer(w, q, func(string) bool { return true })
		defer close(release)
		w.Type("e") // submitted while the server works
		waitStarted(t, started, "e")
		must(t, w.Press("enter"))
		release <- struct{}{}
		synctest.Wait()
		wantClosed(t, w, "after submitting while the server works")
		if n := w.Find("submitted"); n == nil || n.Label != "level:e" {
			t.Fatalf("submitted %+v", n)
		}

		w.Type("r") // left while the server works
		waitStarted(t, started, "er")
		w.Focus("theme")
		release <- struct{}{}
		synctest.Wait()
		wantClosed(t, w, "after leaving while the server works")
	})
}

// With the list closed Up and Down browse the history on the first and
// last line; with it open they move the selection; between lines they
// move the caret.
func TestBrowseHistory(t *testing.T) {
	_, w := open(t, ui.HeadlessOptions{})
	h := sampleHistory
	must(t, w.Click("query")) // opens the history list
	must(t, w.Press("down"))
	if _, sel := completions(w); sel != 0 {
		t.Fatalf("Down in the open list selected %d", sel)
	}
	wantText(t, w, "", 0)
	must(t, w.Press("escape"))
	for _, step := range []struct{ key, text string }{
		{"up", h[0]}, {"up", h[1]}, {"down", h[0]}, {"down", ""}, {"down", ""},
	} {
		must(t, w.Press(step.key))
		wantText(t, w, step.text, len(step.text))
		wantClosed(t, w, "browsing with "+step.key)
	}

	draft := "level:\"error\"\n| SELECT 1"
	w.Type(`level:"error"`)
	must(t, w.Press("shift-enter"))
	w.Type("| SELECT 1")
	wantClosed(t, w, "nothing to complete") // no Escape: with the list closed it leaves the editor
	wantText(t, w, draft, len(draft))
	must(t, w.Press("down")) // last line, not browsing: nothing to do
	wantText(t, w, draft, len(draft))
	must(t, w.Press("up")) // second line: the caret moves up
	if text, caret, _ := w.FieldText("query"); text != draft || caret > len(`level:"error"`) {
		t.Fatalf("Up on the second line: %q caret %d", text, caret)
	}
	must(t, w.Press("up")) // first line: the history
	wantText(t, w, h[0], len(h[0]))
	must(t, w.Press("down")) // back to the draft
	wantText(t, w, draft, len(draft))
}

func TestBrowseHistoryKeepsWrappedLines(t *testing.T) {
	_, w := open(t, ui.HeadlessOptions{Width: 340, Height: 520})
	must(t, w.Click("query"))
	draft := strings.Repeat("123456789 ", 12) + "42"
	must(t, w.SetClipboardData(ui.TextPackage(draft)))
	must(t, w.Press("mod-v"))
	wantClosed(t, w, "after paste")
	move := func(key, want string) {
		t.Helper()
		_, from, _ := w.FieldText("query")
		must(t, w.Press(key))
		text, caret, _ := w.FieldText("query")
		moved := key == "up" && caret < from || key == "down" && caret > from
		if text != want || caret <= 0 || caret >= len(want) || !moved {
			t.Fatalf("%s from %d: %q caret %d, want a move between visual lines", key, from, text, caret)
		}
	}
	move("up", draft)
	move("up", draft)

	// A selection at the start is still an editor operation.
	must(t, w.Press("mod-a"))
	must(t, w.Press("left"))
	must(t, w.Press("shift-right"))
	must(t, w.Press("up"))
	wantText(t, w, draft, 0)
	must(t, w.Press("up"))
	h := sampleHistory[0]
	wantText(t, w, h, len(h))

	// Down while browsing can restore the draft, but not inside a wrapped item.
	must(t, w.Press("mod-a"))
	must(t, w.Press("left"))
	move("down", h)
	move("down", h)
	must(t, w.Press("mod-a"))
	must(t, w.Press("right"))
	must(t, w.Press("down"))
	wantText(t, w, draft, len(draft))
}

// SQL functions show an info panel next to the list while selected.
func TestFunctionInfo(t *testing.T) {
	_, w := open(t, ui.HeadlessOptions{})
	must(t, w.Click("query"))
	w.Type("* | SELECT avg")
	wantList(t, w, "avg(KEY)", "HAVING")
	if w.Find("query/completion-info") != nil {
		t.Fatal("info panel with nothing selected")
	}
	must(t, w.Press("down"))
	info, found := w.Find("query/completion-info"), false
	info.Walk(func(n *ui.SemNode) { found = found || n.Label == "Returns the arithmetic mean of KEY." })
	if !found {
		t.Fatalf("info panel %+v", info)
	}
	must(t, w.Press("enter"))
	wantText(t, w, "* | SELECT avg(KEY)", 19)
}

// A click on a row accepts it and keeps the focus in the editor; an Agent
// activating a row accepts it too; set_value closes the list.
func TestClickAndAgent(t *testing.T) {
	q, w := open(t, ui.HeadlessOptions{})
	must(t, w.Click("query"))
	w.Type("hos")
	wantList(t, w, "host")
	must(t, w.Click("query/completions/0"))
	wantText(t, w, "host:", 5)
	if w.Focused() != "query" {
		t.Fatalf("focus %q after clicking a row", w.Focused())
	}
	w.Settle()
	wantList(t, w, `"web-1"`, `"web-2"`, `"web-3"`)

	c := w.Agent()
	_, err := c.Hello(agent.HelloParams{Client: "test", Capabilities: []string{agent.CapMutate}})
	must(t, err)
	obs, err := c.Observe(agent.ObserveParams{})
	must(t, err)
	_, err = c.Act(agent.ActParams{Rev: obs.Rev, Target: "query/completions/1", Op: agent.OpActivate})
	must(t, err)
	wantText(t, w, `host:"web-2" `, 13)
	if labels, _ := completions(w); len(labels) == 0 {
		t.Fatal("no retrigger after an Agent accepted a value")
	}
	obs, err = c.Observe(agent.ObserveParams{})
	must(t, err)
	_, err = c.Act(agent.ActParams{Rev: obs.Rev, Target: "query", Op: agent.OpSetValue, Value: json.RawMessage(`"level:"`)})
	must(t, err)
	w.Settle()
	wantClosed(t, w, "after set_value")
	var text string
	w.Run(func(*ui.App) { text = q.text })
	if text != "level:" {
		t.Fatalf("value after set_value %q", text)
	}
}

func TestManualThemeSurvivesSystemChanges(t *testing.T) {
	q, w := open(t, ui.HeadlessOptions{})
	w.Run(func(app *ui.App) {
		app.OnSystemPreferencesChange(func(p ui.SystemPreferences) { q.setDark(app, p.Appearance == ui.AppearanceDark) })
	})
	check := func(system ui.Appearance, button string) {
		t.Helper()
		w.SetSystemPreferences(ui.SystemPreferences{Appearance: system})
		if n := w.Find("theme"); n == nil || n.Label != button {
			t.Fatalf("system %v: theme button = %+v, want %q", system, n, button)
		}
	}
	check(ui.AppearanceDark, "Light theme")
	check(ui.AppearanceLight, "Dark theme")
	must(t, w.Click("theme"))
	check(ui.AppearanceDark, "Light theme")
	check(ui.AppearanceLight, "Light theme")
	must(t, w.Click("theme"))
	check(ui.AppearanceDark, "Dark theme")
}

// Syntax colors follow a theme switch. It needs the GPU renderer (skipped
// without one); with $AMBI_SCREENSHOT_DIR set it also writes the
// screenshots for review.
func TestSyntaxColorsFollowTheme(t *testing.T) {
	const scale = 2
	_, w := open(t, ui.HeadlessOptions{Width: 900, Height: 520, Scale: scale})
	must(t, w.Click("query"))
	w.Type(`level:error AND status>=500 | SELECT count(*) AS cnt`)
	must(t, w.Press("escape")) // cnt matches count(*) and others
	wantClosed(t, w, "after Escape")
	shot := func() *image.RGBA {
		t.Helper()
		img, err := w.Screenshot()
		if errs := w.Errors(); len(errs) > 0 {
			t.Fatal(errs)
		}
		if gpu, ok := errors.AsType[*ui.GPUError](err); errors.Is(err, ui.ErrNoRenderer) &&
			(!ok || gpu.Stage == ui.GPUStageLibrary || gpu.Stage == ui.GPUStageAdapter || gpu.Stage == ui.GPUStageDevice) {
			t.Skip(err)
		}
		must(t, err)
		return img
	}
	for _, name := range []string{"light", "dark"} {
		colors := &lightSyntax
		if name == "dark" {
			must(t, w.Click("theme"))
			colors = &darkSyntax
		}
		img := shot()
		save(t, img, "query-"+name+".png")
		b := w.Find("query").Bounds
		box := image.Rect(int(b[0]*scale), int(b[1]*scale), int((b[0]+b[2])*scale), int((b[1]+b[3])*scale))
		for kind, c := range map[string]ui.Color{"keyword": colors[TokenKeyword], "property": colors[TokenProperty],
			"function": colors[TokenFunction], "number": colors[TokenNumber]} {
			if countColor(img, box, c) == 0 {
				t.Errorf("%s theme: no %s pixels in the editor", name, kind)
			}
		}
	}
	// The list with matches and a function's info panel, for review only.
	for _, name := range []string{"dark", "light"} {
		if name == "light" {
			must(t, w.Click("theme"))
		}
		w.Focus("query")
		must(t, w.Press("end"))
		w.Type(", avg")
		must(t, w.Press("down"))
		save(t, shot(), "query-completion-"+name+".png")
	}
}

func countColor(img *image.RGBA, r image.Rectangle, c ui.Color) int {
	near := func(v uint8, f float32) bool { d := int(v) - int(f*255+0.5); return -10 <= d && d <= 10 }
	n := 0
	for y := r.Min.Y; y < r.Max.Y; y++ {
		for x := r.Min.X; x < r.Max.X; x++ {
			if p := img.RGBAAt(x, y); near(p.R, c.R) && near(p.G, c.G) && near(p.B, c.B) {
				n++
			}
		}
	}
	return n
}

func save(t *testing.T, img image.Image, name string) {
	dir := os.Getenv("AMBI_SCREENSHOT_DIR")
	if dir == "" {
		return
	}
	f, err := os.Create(filepath.Join(dir, name))
	must(t, err)
	defer f.Close()
	must(t, png.Encode(f, img))
}

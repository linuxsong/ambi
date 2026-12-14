//go:build ambi_metrics

package ui

import (
	"bufio"
	"encoding/csv"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
)

// runsOf describes h's view and component runs since the last call, one
// "kind scope cause[:id] runs/wasted" per viewRuns, frames separated by "|".
func runsOf(h *Headless, r *metricsRecorder) string {
	var runs []viewRuns
	h.do(func() { runs = r.DrainViews() })
	var b strings.Builder
	for i, v := range runs {
		if i > 0 {
			if v.Gen != runs[i-1].Gen {
				b.WriteString(" | ")
			} else {
				b.WriteString("; ")
			}
		}
		kind := "view"
		if v.Component {
			kind = "component " + typeName(v.Type)
		}
		fmt.Fprintf(&b, "%s %q %s", kind, v.Scope, v.Cause)
		if v.CauseID != "" {
			b.WriteString(":" + v.CauseID)
		}
		fmt.Fprintf(&b, " %d/%d", v.Runs, v.Wasted)
		if v.Time <= 0 {
			b.WriteString(" untimed")
		}
	}
	return b.String()
}

type runsCard struct {
	ComponentBase
	n *int
}

func (c *runsCard) Build(cx *Cx) Element { return Text(fmt.Sprint(*c.n)).ID("card") }

// Each Render and Build is counted under the cause of its last
// invalidation.
func TestViewRunsCauses(t *testing.T) {
	count, renderNotify, showExtra := 0, false, false
	var handle *Handle
	counter := newView(func(cx *Cx) Element {
		handle = cx.Handle()
		if renderNotify {
			renderNotify = false
			cx.Notify()
		}
		return Div().ID("c").Child(Button("inc", "+").OnClick(func(*Cx) { count++ }), &runsCard{n: &count})
	})
	sized := newView(func(cx *Cx) Element { return Text(fmt.Sprint(cx.WindowSize().Width)) })
	poker := newView(func(cx *Cx) Element {
		return Button("poke", "poke").OnClick(func(cx *Cx) { cx.NotifyView(counter) })
	})
	extra := newView(func(cx *Cx) Element { return Text("extra") })
	var root *viewFunc
	root = newView(func(cx *Cx) Element {
		d := Div().ID("root").Child(Div().ID("a").Child(Embed(counter)), Div().ID("s").Child(Embed(sized)), Div().ID("p").Child(Embed(poker)))
		if showExtra {
			d.Child(Div().ID("x").Child(Embed(extra)))
		}
		return d
	})
	h := NewHeadless(root, HeadlessOptions{Width: 400, Height: 300})
	defer h.Close()
	noErrors(t, h)
	var r *metricsRecorder
	h.do(func() { r = h.w.enableMetrics() })

	for _, step := range []struct {
		name string
		do   func()
		want string
	}{
		{"new view", func() { h.do(func() { showExtra = true; h.w.invalidate(root) }) },
			`view "" other 1/0; view "root/x" new 1/0`},
		{"event", func() { must(t, h.Click("root/a/c/inc")) },
			`view "root/a" event:root/a/c/inc 1/0; component *ui.runsCard "root/a/c" owner 1/0`},
		{"notify view", func() { must(t, h.Click("root/p/poke")) },
			`view "root/a" notify-view:*ui.viewFunc 1/0; view "root/p" event:root/p/poke 1/0; component *ui.runsCard "root/a/c" owner 1/0`},
		{"handle and notify", func() {
			renderNotify = true
			handle.Update(func(*Cx) {})
			h.Settle()
		}, `view "root/a" handle 1/0; component *ui.runsCard "root/a/c" owner 1/0 | view "root/a" notify 1/0; component *ui.runsCard "root/a/c" owner 1/0`},
		{"window size", func() { h.Resize(500, 300, 1) }, `view "root/s" window-size 1/0`},
	} {
		step.do()
		noErrors(t, h)
		if got := runsOf(h, r); got != step.want {
			t.Errorf("%s:\n got %s\nwant %s", step.name, got, step.want)
		}
	}
}

// With AMBI_PROFILE_WASTED, a run whose output equals the previous one is
// wasted: a view's, or the component's built at the same place.
func TestViewRunsWasted(t *testing.T) {
	a, b := 1, 1
	owner := newView(func(cx *Cx) Element {
		return Div().ID("o").Child(Text(fmt.Sprint(a)), &runsCard{n: &b})
	})
	h := NewHeadless(newView(func(cx *Cx) Element { return Div().ID("root").Child(Embed(owner)) }), HeadlessOptions{Width: 400, Height: 300})
	defer h.Close()
	noErrors(t, h)
	var r *metricsRecorder
	h.do(func() { r = h.w.enableMetrics(); h.w.enableWasted() })
	bump := func(da, db int) {
		h.do(func() { a, b = a+da, b+db; h.w.invalidate(owner) })
	}
	bump(0, 0) // the first twins
	runsOf(h, r)
	for _, step := range []struct {
		da, db int
		want   string
	}{
		{0, 0, `view "root" other 1/1; component *ui.runsCard "root/o" owner 1/1`},
		{1, 0, `view "root" other 1/0; component *ui.runsCard "root/o" owner 1/1`},
		{0, 1, `view "root" other 1/1; component *ui.runsCard "root/o" owner 1/0`}, // the card holds the same pointer
		{0, 0, `view "root" other 1/1; component *ui.runsCard "root/o" owner 1/1`},
	} {
		bump(step.da, step.db)
		if got := runsOf(h, r); got != step.want {
			t.Errorf("a+%d b+%d:\n got %s\nwant %s", step.da, step.db, got, step.want)
		}
	}
	if n := len(notifyErrors(h)); n != 0 {
		t.Fatalf("wasted counting reported %d AMBI_VERIFY_NOTIFY errors", n)
	}
}

type runsPair[K, V any] struct{ ComponentBase }

func (*runsPair[K, V]) Build(cx *Cx) Element { return Text("pair") }

// A run whose output holds a function computing content is not known to
// be wasted: the function might return something else now. Event handlers
// do not count.
func TestViewRunsWastedOpaque(t *testing.T) {
	rows := []string{"a"}
	list := newView(func(cx *Cx) Element {
		return List("l", Slice(rows, func(s string) string { return s }), func(cx *Cx, s string, _ int) Element { return Text(s) })
	})
	button := newView(func(cx *Cx) Element { return Button("b", "b").OnClick(func(*Cx) {}) })
	h := NewHeadless(newView(func(cx *Cx) Element {
		return Div().Child(Div().ID("l").Child(Embed(list)), Div().ID("b").Child(Embed(button)))
	}), HeadlessOptions{Width: 400, Height: 300})
	defer h.Close()
	noErrors(t, h)
	var r *metricsRecorder
	h.do(func() { r = h.w.enableMetrics(); h.w.enableWasted() })
	for range 2 {
		h.do(func() { h.w.invalidate(list); h.w.invalidate(button) })
	}
	want := `view "b" other 1/0; view "l" other 1/0 | view "b" other 1/1; view "l" other 1/0`
	if got := runsOf(h, r); got != want {
		t.Errorf("\n got %s\nwant %s", got, want)
	}
}

// views.csv has a row per view or component type and cause in each built
// frame, quoted where CSV needs it: generic type names hold commas.
// AMBI_PROFILE_WASTED counts the runs after the first as wasted.
func TestProfileViews(t *testing.T) {
	p, err := startProfileSession(t.TempDir(), 0, true)
	if err != nil {
		t.Fatal(err)
	}
	v := newView(func(cx *Cx) Element { return Div().ID("root").Child(&runsPair[int, string]{}) })
	h := NewHeadless(v, HeadlessOptions{Width: 400, Height: 300})
	defer h.Close()
	noErrors(t, h)
	h.do(func() {
		h.app.profile = p
		h.app.profileWindow(h.w)
	})
	for range 3 {
		h.do(func() { h.w.invalidate(v) })
	}
	h.do(func() { h.app.stopProfile() })
	noErrors(t, h)
	f, err := os.Open(filepath.Join(p.dir, "views.csv"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	rows, err := csv.NewReader(f).ReadAll()
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 7 || !slices.Equal(rows[0], viewColumns[:]) {
		t.Fatalf("views.csv: %q", rows)
	}
	col := func(name string) int { return slices.Index(viewColumns[:], name) }
	for i, row := range rows[1:] {
		want := []string{"view", "*ui.viewFunc", "", "", "other"}
		if i%2 == 1 {
			want = []string{"component", "*ui.runsPair[int,string]", "*ui.viewFunc", "root", "owner"}
		}
		got := []string{row[col("kind")], row[col("type")], row[col("owner")], row[col("scope")], row[col("cause")]}
		wasted := "1"
		if i < 2 {
			wasted = "0"
		}
		if !slices.Equal(got, want) || row[col("window")] != h.w.id || row[col("runs")] != "1" || row[col("wasted")] != wasted {
			t.Errorf("row %d: %q, want %q, wasted %s", i, row, want, wasted)
		}
	}
	if info := readRunInfo(t, p.dir); info["wasted"] != "1" {
		t.Errorf("run.txt: %v", info)
	}
}

func TestProfileViewsAllocateNothing(t *testing.T) {
	count := 0
	v := newView(func(cx *Cx) Element { return Div().Child(Text(fmt.Sprint(count%2)), &runsCard{n: &count}) })
	h := NewHeadless(v, HeadlessOptions{Width: 400, Height: 300})
	defer h.Close()
	noErrors(t, h)
	p := newProfileSession(t.TempDir(), time.Now(), 0)
	p.frames, p.views = bufio.NewWriter(io.Discard), bufio.NewWriter(io.Discard)
	var allocs uint64
	h.do(func() {
		h.w.enableProfile(p)
		e := h.w.views[v]
		comp := &runsCard{n: &count}
		frame := func() {
			h.w.metricFrameStart(false)
			h.w.invalidate(v)
			e.dirty = true
			run := h.w.metricRenderStart(e)
			e.dirty = false
			h.w.metricRenderEnd(e, run.stop(), false)
			run = h.w.metricBuildStart(e, comp, "", LayoutDirectionAutomatic, h.w.app.theme, true)
			h.w.metricBuildEnd(v, comp, "", run.stop(), true)
			h.w.metricFrameEnd()
		}
		frame()
		var before, after runtime.MemStats
		runtime.ReadMemStats(&before)
		for range 100 {
			frame()
		}
		runtime.ReadMemStats(&after)
		allocs = after.Mallocs - before.Mallocs
	})
	if allocs != 0 || p.err != nil {
		t.Fatalf("%d allocations in 100 frames' view runs; error %v", allocs, p.err)
	}
}

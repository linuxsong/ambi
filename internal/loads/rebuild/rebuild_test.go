package rebuild

import (
	"runtime"
	"strconv"
	"strings"
	"testing"

	"github.com/linuxsong/ambi/ui"
)

// BenchmarkRebuild measures a frame of the workspace. switch is a Step to
// the next page, rebuilding the page's whole subtree; window opens a
// secondary window showing a page and closes the previous one.
func BenchmarkRebuild(b *testing.B) {
	for _, c := range []struct {
		name string
		op   func(ws *Workspace) func(*ui.Cx)
	}{
		{"switch", func(ws *Workspace) func(*ui.Cx) { return ws.Step }},
		{"window", func(ws *Workspace) func(*ui.Cx) { return ws.OpenSecondary }},
	} {
		b.Run(c.name, func(b *testing.B) {
			var handle *ui.Handle
			ws := New(Options{Seed: 1, OnStart: func(h *ui.Handle) { handle = h }})
			h := ui.NewHeadless(ws, ui.HeadlessOptions{Width: Width, Height: Height, ManualClock: true})
			defer h.Close()
			update := c.op(ws)
			step := func(*ui.App) { handle.Update(update) }
			for range 4 * int(Pages) {
				h.Run(step)
			}
			b.ReportAllocs()
			runtime.GC()
			b.ResetTimer()
			for range b.N {
				h.Run(step)
			}
			b.StopTimer()
			if errs := h.Errors(); len(errs) > 0 {
				b.Fatal(errs)
			}
		})
	}
}

// TestRebuild steps the workspace through every page twice over and two
// secondary windows. Each page must show all its items and replace the
// previous page, the navigation must check the page shown, and each
// secondary window must replace the previous one.
func TestRebuild(t *testing.T) {
	var handle *ui.Handle
	ws := New(Options{Seed: 5, Windows: true, OnStart: func(h *ui.Handle) { handle = h }})
	h := ui.NewHeadless(ws, ui.HeadlessOptions{Width: Width, Height: Height, ManualClock: true})
	defer h.Close()
	if handle == nil {
		t.Fatal("OnStart did not run")
	}
	items := [Pages]struct {
		prefix string
		n      int
	}{PageTable: {"r", TableRows}, PageCards: {"c", Cards}, PageForm: {"f", Fields}, PageDocument: {"p", Paragraphs}}
	check := func(step int, p Page) {
		t.Helper()
		for q := range Pages {
			if body := h.Find("main/" + q.String()); (body != nil) != (q == p) {
				t.Fatalf("step %d: page %s shown %v while showing %s", step, q, body != nil, p)
			}
			if n := h.Find("nav/" + q.String()); n == nil || n.Checked == nil || *n.Checked != (q == p) {
				t.Fatalf("step %d: navigation button %s is %+v while showing %s", step, q, n, p)
			}
		}
		if got := countItems(h.Find("main/"+p.String()), "main/"+p.String()+"/"+items[p].prefix); got != items[p].n {
			t.Fatalf("step %d: page %s shows %d items, want %d", step, p, got, items[p].n)
		}
	}
	check(0, PageTable)
	for i := 1; i <= 2*WindowEvery; i++ {
		h.Run(func(*ui.App) { handle.Update(ws.Step) })
		p := Page(i) % Pages
		if ws.Page() != p {
			t.Fatalf("step %d: page %s, want %s", i, ws.Page(), p)
		}
		check(i, p)
		windows := h.Windows()
		want := 1
		if i >= WindowEvery {
			want = 2
		}
		if len(windows) != want {
			t.Fatalf("step %d: %d windows, want %d", i, len(windows), want)
		}
		if want == 2 {
			n := i / WindowEvery
			sp := Page(n) % Pages
			title := windows[1].Find("title")
			if wantTitle := "Window " + strconv.Itoa(n) + ": " + sp.String(); title == nil || title.Label != wantTitle {
				t.Fatalf("step %d: secondary window title %+v, want %q", i, title, wantTitle)
			}
			if got := countItems(windows[1].Find(sp.String()), sp.String()+"/"+items[sp].prefix); got != items[sp].n {
				t.Fatalf("step %d: secondary window shows %d items of %s, want %d", i, got, sp, items[sp].n)
			}
		}
	}
	h.Run(func(*ui.App) { handle.Update(func(*ui.Cx) { ws.Stop() }) })
	if n := len(h.Windows()); n != 1 {
		t.Fatalf("%d windows after Stop, want 1", n)
	}
	if s, want := ws.Summary(), "40 page switches, 2 secondary windows"; !strings.Contains(s, want) {
		t.Fatalf("summary %q, want %q", s, want)
	}
	if errs := h.Errors(); len(errs) > 0 {
		t.Fatal(errs)
	}
}

// countItems counts the nodes in n whose ID is prefix followed by a
// number.
func countItems(n *ui.SemNode, prefix string) int {
	if n == nil {
		return -1
	}
	count := 0
	n.Walk(func(c *ui.SemNode) {
		if rest, ok := strings.CutPrefix(c.ID, prefix); ok {
			if _, err := strconv.Atoi(rest); err == nil {
				count++
			}
		}
	})
	return count
}

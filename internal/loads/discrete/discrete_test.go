package discrete

import (
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/linuxsong/ambi/ui"
)

// settle is how long a step lets the popup and dialog motion run: the
// manual clock jumps past it, so a step renders the input's frame and the
// motion's last.
const settle = time.Second

// shownOptions is how many options of the dropdown fit in its list from
// the top (the list is 280 high, an option 28).
const shownOptions = 8

// BenchmarkDiscrete measures one discrete input, alternately opening and
// closing a popup layer or the dialog, with the motion it starts:
//
//   - menu: a click on the menu button opens the menu, a click on an item
//     picks it (cycling through the items);
//   - dialog: a click on "Rename…" opens the dialog, Enter confirms it or
//     Escape cancels it, alternately;
//   - select: a click on the dropdown opens it, a click on an option chooses
//     it (cycling through the first shownOptions, which the list shows
//     without scrolling).
func BenchmarkDiscrete(b *testing.B) {
	for _, c := range []struct {
		name string
		step func(*ui.Headless, int)
	}{
		{"menu", func(h *ui.Headless, i int) {
			if i%2 == 0 {
				click(b, h, "menu")
			} else {
				click(b, h, "menu/menu/item"+strconv.Itoa(i/2%MenuItems))
			}
		}},
		{"dialog", func(h *ui.Headless, i int) {
			switch i % 4 {
			case 0, 2:
				click(b, h, "open-dialog")
			case 1:
				press(b, h, "enter")
			case 3:
				press(b, h, "escape")
			}
		}},
		{"select", func(h *ui.Headless, i int) {
			if i%2 == 0 {
				click(b, h, "select")
			} else {
				opts := h.Find("select/options")
				if opts == nil || len(opts.Children) < shownOptions {
					b.Fatalf("select options missing: %+v", opts)
				}
				click(b, h, opts.Children[i/2%shownOptions].ID)
			}
		}},
	} {
		b.Run(c.name, func(b *testing.B) {
			h := ui.NewHeadless(NewPanel(1), ui.HeadlessOptions{Width: Width, Height: Height, ManualClock: true})
			defer h.Close()
			i := 0
			step := func() {
				c.step(h, i)
				h.Advance(settle)
				i++
			}
			for range 40 {
				step()
			}
			b.ReportAllocs()
			runtime.GC()
			b.ResetTimer()
			for range b.N {
				step()
			}
			b.StopTimer()
			if errs := h.Errors(); len(errs) > 0 {
				b.Fatal(errs)
			}
		})
	}
}

func click(tb testing.TB, h *ui.Headless, id string) {
	tb.Helper()
	if err := h.Click(id); err != nil {
		tb.Fatal(err)
	}
}

func press(tb testing.TB, h *ui.Headless, keys string) {
	tb.Helper()
	if err := h.Press(keys); err != nil {
		tb.Fatal(err)
	}
}

// TestPanel runs the operations of the e2e sequence once each and checks
// their effect.
func TestPanel(t *testing.T) {
	p := NewPanel(2)
	h := ui.NewHeadless(p, ui.HeadlessOptions{Width: Width, Height: Height, ManualClock: true})
	defer h.Close()
	step := func(what string, do func()) {
		t.Helper()
		do()
		h.Advance(settle)
		if errs := h.Errors(); len(errs) > 0 {
			t.Fatalf("%s: %v", what, errs)
		}
	}
	status := func() string {
		t.Helper()
		n := h.Find("status")
		if n == nil {
			t.Fatal("no status")
		}
		return n.Label
	}
	if n := h.Find("table"); n == nil || n.Bounds[3] < Height/2 {
		t.Fatalf("table %v, want it to fill most of the window", n)
	}

	step("open the menu", func() { click(t, h, "menu") })
	if h.Find("menu/menu/item"+strconv.Itoa(MenuItems-1)) == nil {
		t.Fatal("the menu did not open with all its items")
	}
	step("pick an item", func() { click(t, h, "menu/menu/item3") })
	if h.Find("menu/menu") != nil || p.picks != 1 || !strings.HasPrefix(status(), "Move to…") {
		t.Fatalf("picking item3: menu open %v, %d picks, status %q", h.Find("menu/menu") != nil, p.picks, status())
	}
	step("open the menu", func() { click(t, h, "menu") })
	step("close it with Escape", func() { press(t, h, "escape") })
	if h.Find("menu/menu") != nil || p.picks != 1 {
		t.Fatal("Escape did not close the menu without picking")
	}

	step("open the dialog", func() { click(t, h, "open-dialog") })
	if f := h.Focused(); f != "dialog/body/name" {
		t.Fatalf("the dialog focused %q, want dialog/body/name", f)
	}
	step("confirm with Enter", func() { press(t, h, "enter") })
	step("open the dialog", func() { click(t, h, "open-dialog") })
	step("cancel with Escape", func() { press(t, h, "escape") })
	step("open the dialog", func() { click(t, h, "open-dialog") })
	step("click confirm", func() { click(t, h, "dialog/confirm") })
	if h.Find("dialog") != nil || p.confirms != 2 || p.cancels != 1 || status() != "Renamed to Quarterly report" {
		t.Fatalf("dialog open %v, %d confirmed, %d cancelled, status %q", h.Find("dialog") != nil, p.confirms, p.cancels, status())
	}
	if f := h.Focused(); f != "open-dialog" {
		t.Fatalf("closing the dialog focused %q, want open-dialog", f)
	}

	step("open the dropdown", func() { click(t, h, "select") })
	step("choose an option", func() {
		opts := h.Find("select/options")
		if opts == nil || len(opts.Children) <= 5 {
			t.Fatalf("select options missing: %+v", opts)
		}
		click(t, h, opts.Children[5].ID)
	})
	step("open the dropdown", func() { click(t, h, "select") })
	step("close it with Escape", func() { press(t, h, "escape") })
	if h.Find("select/options") != nil || p.option != 5 || p.changes != 1 || status() != p.options[5] {
		t.Fatalf("dropdown open %v, option %d, %d changes, status %q", h.Find("select/options") != nil, p.option, p.changes, status())
	}
	want := "discrete: 100 rows, 1 menu picks, 2 dialogs confirmed, 1 cancelled, 1 options chosen"
	if s := p.Summary(); s != want {
		t.Fatalf("summary %q, want %q", s, want)
	}
}

func TestNewPanel(t *testing.T) {
	a, b := NewPanel(1), NewPanel(1)
	if a.rows != b.rows || a.rows == NewPanel(2).rows {
		t.Fatal("the table is not determined by the seed")
	}
	if len(a.options) != Options {
		t.Fatalf("%d options, want %d", len(a.options), Options)
	}
}

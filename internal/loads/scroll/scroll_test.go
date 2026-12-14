package scroll

import (
	"runtime"
	"strconv"
	"strings"
	"testing"

	"github.com/linuxsong/ambi/ui"
)

// scrollStep is the distance of one benchmark scroll: a few lines of a
// trackpad gesture's frame, or a fifth of a wheel notch.
const scrollStep = 24

// BenchmarkScroll measures a frame of each scrolling load:
//
//   - scroll: a precise scroll of scrollStep under a still pointer, so the
//     hovered row changes as rows pass under it;
//   - jump: a Jump to a pseudo-random row, which builds a whole new
//     viewport of rows;
//   - plain-N/scroll: the same scroll of a plain scroll container of N
//     rows, all built and without hover styles, so only the offset
//     changes (ADR-096).
func BenchmarkScroll(b *testing.B) {
	loads := []struct {
		name string
		view func() *View
	}{
		{"list", func() *View { return NewList(1) }},
		{"log", func() *View { return NewLog(1, LogLines) }},
	}
	for _, l := range loads {
		v := l.view()
		b.Run(l.name+"/scroll", func(b *testing.B) { benchScroll(b, v) })
		b.Run(l.name+"/jump", func(b *testing.B) {
			h := open(b, v)
			defer h.Close()
			row := uint64(1)
			step := func() {
				row = row*6364136223846793005 + 1442695040888963407
				if err := h.Dispatch(Jump.With(int(row>>33) % v.Len())); err != nil {
					b.Fatal(err)
				}
			}
			for range 20 {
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
	for _, rows := range []int{3000, 30_000} {
		v := newPlain(rows)
		b.Run("plain-"+strconv.Itoa(rows)+"/scroll", func(b *testing.B) { benchScroll(b, v) })
	}
}

// rowView is a load whose list, of full ID "list", has uniform rows.
type rowView interface {
	ui.View
	Len() int
	RowHeight() float32
}

// benchScroll measures a precise scroll of scrollStep of v's list.
func benchScroll(b *testing.B, v rowView) {
	h := open(b, v)
	defer h.Close()
	// Scroll down, and back up before the end, so that each step moves the
	// list.
	span := int(float32(v.Len())*v.RowHeight()) - 2*Height
	pos, dir := 0, 1
	step := func() {
		if pos+dir*scrollStep < 0 || pos+dir*scrollStep > span {
			dir = -dir
		}
		pos += dir * scrollStep
		if err := h.Scroll("list", float32(dir*scrollStep)); err != nil {
			b.Fatal(err)
		}
	}
	for range 60 {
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
}

// open shows v in a headless window with the pointer over the list.
func open(tb testing.TB, v ui.View) *ui.Headless {
	tb.Helper()
	h := ui.NewHeadless(v, ui.HeadlessOptions{Width: Width, Height: Height, ManualClock: true})
	if err := h.Hover("list"); err != nil {
		h.Close()
		tb.Fatal(err)
	}
	return h
}

// rows returns the IDs of the list rows in the list's viewport, top to
// bottom, and fails unless they tile it without gaps. Rows built above and
// below the viewport are left out.
func rows(t *testing.T, h *ui.Headless, v *View) []string {
	t.Helper()
	list := h.Find("list")
	if list == nil {
		t.Fatal("no list")
	}
	var ids []string
	bottom := list.Bounds[1]
	for _, c := range list.Children {
		if c.Role != string(ui.RoleRow) || c.Bounds[1]+c.Bounds[3] <= list.Bounds[1] ||
			c.Bounds[1] >= list.Bounds[1]+list.Bounds[3] {
			continue
		}
		if c.Bounds[3] != v.RowHeight() {
			t.Fatalf("row %s is %v tall, want %v", c.ID, c.Bounds[3], v.RowHeight())
		}
		if len(ids) > 0 && c.Bounds[1] != bottom {
			t.Fatalf("row %s starts at %v, after a row ending at %v", c.ID, c.Bounds[1], bottom)
		}
		ids = append(ids, c.ID)
		bottom = c.Bounds[1] + c.Bounds[3]
	}
	if visible := list.Bounds[1] + list.Bounds[3]; len(ids) == 0 || bottom < visible {
		t.Fatalf("rows %v end at %v, before the list's bottom %v", ids, bottom, visible)
	}
	return ids
}

func TestScrollList(t *testing.T) {
	v := NewList(3)
	if v.Len() != ListRows {
		t.Fatalf("%d rows, want %d", v.Len(), ListRows)
	}
	names := make(map[string]bool, v.Len())
	badged := 0
	for _, f := range v.files {
		if names[f.name] {
			t.Fatalf("duplicate name %q", f.name)
		}
		names[f.name] = true
		if f.badge != 0 {
			badged++
		}
	}
	if badged < ListRows/8 || badged > ListRows/5 {
		t.Errorf("%d of %d rows have a badge, want about a sixth", badged, ListRows)
	}
	if again := NewList(3); again.files[ListRows-1] != v.files[ListRows-1] {
		t.Error("the same seed generated different files")
	}

	h := open(t, v)
	defer h.Close()
	first := rows(t, h, v)
	if want := "list/" + v.files[0].name; first[0] != want {
		t.Fatalf("first row %s, want %s", first[0], want)
	}
	// 40 steps of 24 px move the list by 960 px, past 34 rows of 28 px.
	for range 40 {
		if err := h.Scroll("list", scrollStep); err != nil {
			t.Fatal(err)
		}
	}
	if got, want := rows(t, h, v)[0], "list/"+v.files[34].name; got != want {
		t.Errorf("after scrolling 960 px the first row is %s, want %s", got, want)
	}
	assertJump(t, h, v, ListRows-1, "list/"+v.files[ListRows-1].name)
	assertJump(t, h, v, ListRows/2, "list/"+v.files[ListRows/2].name)
	if err := h.Dispatch(Jump.With(ListRows)); err == nil {
		t.Error("jumping past the last row succeeded")
	}
	if got, want := v.Summary(), "scroll-list: 100000 rows, 2 jumps"; got != want {
		t.Errorf("summary %q, want %q", got, want)
	}
	if errs := h.Errors(); len(errs) > 0 {
		t.Fatal(errs)
	}
}

func TestScrollLog(t *testing.T) {
	const lines = 50_000
	v := NewLog(5, lines)
	if v.Len() != lines {
		t.Fatalf("%d lines, want %d", v.Len(), lines)
	}
	var counts [4]int
	long := 0
	for i := range lines {
		counts[v.log.levels[i]]++
		s := v.log.line(i)
		if s == "" || strings.ContainsAny(s, "\n\r") {
			t.Fatalf("line %d is %q", i, s)
		}
		if strings.Contains(s, " trace=") {
			long++
		}
	}
	for l, n := range counts {
		if n == 0 {
			t.Errorf("no %s lines", severity(l))
		}
	}
	if long < lines/7 || long > lines/4 {
		t.Errorf("%d of %d lines carry a trace, want about a fifth", long, lines)
	}

	h := open(t, v)
	defer h.Close()
	if got := rows(t, h, v); got[0] != "list/0" {
		t.Fatalf("first row %s, want list/0", got[0])
	}
	line := h.Find("list/0").Label
	if want := "1 " + v.log.levels[0].String() + " " + v.log.line(0); strings.TrimSpace(line) != want {
		t.Errorf("first row reads %q, want %q", line, want)
	}
	for range 40 { // 960 px past 48 rows of 20 px
		if err := h.Scroll("list", scrollStep); err != nil {
			t.Fatal(err)
		}
	}
	if got := rows(t, h, v)[0]; got != "list/48" {
		t.Errorf("after scrolling 960 px the first row is %s, want list/48", got)
	}
	assertJump(t, h, v, lines-1, "list/49999")
	if errs := h.Errors(); len(errs) > 0 {
		t.Fatal(errs)
	}
}

// assertJump jumps to row and checks that it is in the window.
func assertJump(t *testing.T, h *ui.Headless, v *View, row int, id string) {
	t.Helper()
	if err := h.Dispatch(Jump.With(row)); err != nil {
		t.Fatal(err)
	}
	for _, got := range rows(t, h, v) {
		if got == id {
			return
		}
	}
	t.Errorf("after jumping to row %d, %s is not in the window", row, id)
}

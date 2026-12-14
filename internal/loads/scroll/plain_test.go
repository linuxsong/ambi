package scroll

import (
	"testing"

	"github.com/linuxsong/ambi/ui"
)

// plainView is a plain scroll container of file rows, all built: the
// non-virtualized counterpart of scroll-list that ADR-096 measures
// scrolling on. Rows have no hover style, so a wheel turning under the
// pointer changes nothing but the offset and the view's build is kept.
type plainView struct {
	files   []file
	renders int
}

func newPlain(rows int) *plainView { return &plainView{files: newFiles(1, rows)} }

func (v *plainView) Len() int           { return len(v.files) }
func (v *plainView) RowHeight() float32 { return listRowHeight }

// Render describes the window: a header and the plain scroll container,
// whose full ID is "list". Each row is a name and a size.
func (v *plainView) Render(cx *ui.Cx) ui.Element {
	v.renders++
	th := cx.Theme()
	list := ui.Div().ID("list").Column().OverflowYScroll().Grow(1)
	for i := range v.files {
		f := &v.files[i]
		list.Child(ui.Div().Row().AlignItems(ui.Center).Gap(10).PaddingX(12).Height(listRowHeight).Shrink(0).
			Child(ui.Text(f.name).Truncate().Grow(1)).
			Child(ui.Text(f.size).Width(70).Shrink(0).TextColor(th.TextMuted)))
	}
	return ui.Div().Column().Background(th.Background).
		Child(ui.Div().ID("header").Row().AlignItems(ui.Center).PaddingX(12).Height(40).Shrink(0).
			Background(th.Surface).BorderBottomWidth(1).BorderColor(th.Border).
			Child(ui.Text("Files").Bold())).
		Child(list)
}

// TestScrollPlain checks that scrolling the plain container moves its rows
// without rendering the view again, which BenchmarkScroll's plain loads
// rely on.
func TestScrollPlain(t *testing.T) {
	t.Setenv("AMBI_VERIFY_NOTIFY", "") // counts Render calls
	v := newPlain(300)
	h := open(t, v)
	defer h.Close()
	first := func() [4]float32 {
		t.Helper()
		list := h.Find("list")
		if list == nil || len(list.Children) == 0 {
			t.Fatal("no list rows")
		}
		return list.Children[0].Bounds
	}
	before, renders := first(), v.renders
	for range 40 {
		if err := h.Scroll("list", scrollStep); err != nil {
			t.Fatal(err)
		}
	}
	if got, want := first()[1], before[1]-40*scrollStep; got != want {
		t.Errorf("after scrolling 960 px the first row is at y %v, want %v", got, want)
	}
	if v.renders != renders {
		t.Errorf("scrolling rendered the view %d times, want 0", v.renders-renders)
	}
	if errs := h.Errors(); len(errs) > 0 {
		t.Fatal(errs)
	}
}

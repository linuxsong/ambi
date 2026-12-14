package ui

import (
	"fmt"
	"testing"
)

func TestWindowSizeRendersOnlyReadingViews(t *testing.T) {
	var responsiveRenders, contentRenders, rootRenders int
	var sizes []Size
	responsive := newView(func(cx *Cx) Element {
		responsiveRenders++
		size := cx.WindowSize()
		sizes = append(sizes, size)
		if size.Width < 768 {
			return Button("drawer", "Menu")
		}
		return Div().ID("sidebar").Width(200).Height(40)
	})
	content := newView(func(cx *Cx) Element {
		contentRenders++
		return Text("content").ID("content")
	})
	root := newView(func(cx *Cx) Element {
		rootRenders++
		return Div().ID("root").Row().Child(Embed(responsive), Embed(content))
	})
	h := NewHeadless(root, HeadlessOptions{Width: 900, Height: 600, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)
	assertWindowSizeElements(t, h, true)

	check := func(width, height, scale float32, responsiveWant int, size Size, wide bool) {
		t.Helper()
		beforeRoot, beforeContent := rootRenders, contentRenders
		h.Resize(width, height, scale)
		noErrors(t, h)
		if responsiveRenders != responsiveWant || rootRenders != beforeRoot || contentRenders != beforeContent {
			t.Fatalf("renders responsive=%d root=%d content=%d, want responsive=%d root=%d content=%d",
				responsiveRenders, rootRenders, contentRenders, responsiveWant, beforeRoot, beforeContent)
		}
		if got := sizes[len(sizes)-1]; got != size {
			t.Fatalf("WindowSize = %+v, want %+v", got, size)
		}
		assertWindowSizeElements(t, h, wide)
	}
	check(700, 600, 1, 2, Size{Width: 700, Height: 600}, false)
	check(700, 600, 2, 2, Size{Width: 700, Height: 600}, false)
	check(700, 500, 2, 3, Size{Width: 700, Height: 500}, false)
	check(900, 500, 2, 4, Size{Width: 900, Height: 500}, true)
}

func assertWindowSizeElements(t *testing.T, h *Headless, wide bool) {
	t.Helper()
	h.do(func() {
		sidebar := h.w.presented.byID.get("root/sidebar") != nil
		drawer := h.w.presented.byID.get("root/drawer") != nil
		if sidebar != wide || drawer == wide {
			t.Errorf("sidebar=%v drawer=%v, want wide=%v", sidebar, drawer, wide)
		}
	})
}

func TestWindowSizeDependencyFollowsLatestRender(t *testing.T) {
	read, renders := true, 0
	v := newView(func(cx *Cx) Element {
		renders++
		if read {
			cx.WindowSize()
		}
		return Text("size").ID("size")
	})
	h := NewHeadless(v, HeadlessOptions{Width: 400, Height: 300, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)

	update(h, v, func() { read = false })
	h.Resize(500, 300, 1)
	noErrors(t, h)
	if renders != 2 {
		t.Fatalf("resize rendered a view that no longer reads WindowSize: %d renders", renders)
	}
	update(h, v, func() { read = true })
	h.Resize(600, 300, 1)
	noErrors(t, h)
	if renders != 4 {
		t.Fatalf("resize did not render the view that reads WindowSize again: %d renders", renders)
	}
}

type windowSizeComponent struct {
	ComponentBase
	builds *int
}

func (c *windowSizeComponent) Build(cx *Cx) Element {
	*c.builds++
	return Text(fmt.Sprint(cx.WindowSize().Width)).ID("width")
}

func TestWindowSizeComponentBuildSubscribesOwner(t *testing.T) {
	renders, builds := 0, 0
	v := newView(func(cx *Cx) Element {
		renders++
		return Div().ID("root").Child(&windowSizeComponent{builds: &builds})
	})
	h := NewHeadless(v, HeadlessOptions{Width: 400, Height: 300, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)

	h.Resize(400, 300, 2)
	noErrors(t, h)
	if renders != 1 || builds != 1 {
		t.Fatalf("scale-only resize rendered %d times and built %d times", renders, builds)
	}
	h.Resize(500, 300, 2)
	noErrors(t, h)
	if renders != 2 || builds != 2 || h.Find("root/width").Label != "500" {
		t.Fatalf("component resize: renders=%d builds=%d label=%q", renders, builds, h.Find("root/width").Label)
	}
}

func TestWindowSizeHandlersDoNotSubscribe(t *testing.T) {
	renders := 0
	var clicked Size
	v := newView(func(cx *Cx) Element {
		renders++
		return Button("size", "Size").OnClick(func(cx *Cx) { clicked = cx.WindowSize() })
	})
	h := NewHeadless(v, HeadlessOptions{Width: 320, Height: 240, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)

	if err := h.Click("size"); err != nil {
		t.Fatal(err)
	}
	if clicked != (Size{Width: 320, Height: 240}) || renders != 2 {
		t.Fatalf("handler got %+v after %d renders", clicked, renders)
	}
	h.Resize(500, 260, 1)
	noErrors(t, h)
	if renders != 2 {
		t.Fatalf("handler read subscribed the view: %d renders", renders)
	}
	if err := h.Click("size"); err != nil {
		t.Fatal(err)
	}
	if clicked != (Size{Width: 500, Height: 260}) {
		t.Fatalf("handler got %+v after resize", clicked)
	}
	h.do(func() {
		if got := (&Cx{w: h.app.appContext()}).WindowSize(); got != (Size{}) {
			t.Errorf("application context WindowSize = %+v, want zero", got)
		}
	})
}

func TestWindowSizeUsesEachWindow(t *testing.T) {
	renders := map[string]int{}
	shared := newView(func(cx *Cx) Element {
		renders[cx.Window().ID()]++
		return Text(fmt.Sprint(cx.WindowSize().Width)).ID("width")
	})
	h := NewHeadless(shared, HeadlessOptions{Width: 400, Height: 300, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)
	var first, second string
	h.Run(func(app *App) {
		first = h.Window().ID()
		second = app.OpenWindow(WindowOptions{Width: 600, Height: 300}, shared).ID()
	})
	ws := h.Windows()
	if len(ws) != 2 {
		t.Fatalf("%d windows", len(ws))
	}
	noErrors(t, ws[1])
	if h.Find("width").Label != "400" || ws[1].Find("width").Label != "600" {
		t.Fatalf("initial widths %q and %q", h.Find("width").Label, ws[1].Find("width").Label)
	}

	h.Resize(500, 300, 1)
	noErrors(t, h)
	if renders[first] != 2 || renders[second] != 1 || h.Find("width").Label != "500" || ws[1].Find("width").Label != "600" {
		t.Fatalf("renders %v, widths %q and %q", renders, h.Find("width").Label, ws[1].Find("width").Label)
	}
}

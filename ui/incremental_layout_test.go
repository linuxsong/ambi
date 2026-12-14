package ui

import (
	"fmt"
	"image"
	"slices"
	"strings"
	"testing"

	"github.com/linuxsong/ambi/internal/layout"
)

func TestIncrementalLayoutStableHandles(t *testing.T) {
	label := "i"
	insert := false
	child := newView(func(cx *Cx) Element { return Text(label).ID("label") })
	v := newView(func(cx *Cx) Element {
		root := Div().ID("root").Column().AlignItems(Start)
		if insert {
			root.Child(Div().Child(Text("anonymous inserted sibling")))
		}
		return root.Child(Embed(child), Button("button", "Unchanged"))
	})
	h := NewHeadless(v, HeadlessOptions{Width: 600, Height: 300, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)
	var old *frame
	ids := map[string]layout.NodeID{}
	h.do(func() {
		old = h.w.presented
		old.byID.each(func(id string, n *node) { ids[id] = n.lid })
	})
	oldWidth := old.byID.get("root/label").bounds.Width
	check := func() {
		t.Helper()
		noErrors(t, h)
		h.do(func() {
			if got := h.w.presented.root.lid; got != old.root.lid {
				t.Errorf("window layout handle changed: %d -> %d", old.root.lid, got)
			}
			for id, want := range ids {
				if got := h.w.presented.byID.get(id).lid; got != want {
					t.Errorf("%s layout handle changed: %d -> %d", id, want, got)
				}
			}
		})
	}
	h.do(func() { h.w.markDirty() })
	check()
	update(h, child, func() { label = "a substantially wider replacement label" })
	check()
	if got := h.Find("root/label").Bounds[2]; got <= oldWidth {
		t.Fatalf("new measure closure kept the old label width: %v <= %v", got, oldWidth)
	}
	update(h, v, func() { insert = true })
	check()
	update(h, v, func() { insert = false })
	check()
	if n := old.byID.get("root/label"); n.bounds.Width != oldWidth || n.text != "i" {
		t.Fatalf("replacing the measurement closure mutated the old node: %q %v", n.text, n.bounds)
	}
}

func TestIncrementalLayoutTextMeasurements(t *testing.T) {
	plain := "short words"
	spans := []TextSpan{Span("first "), Span("second").Italic()}
	fontSize, lineHeight, width := float32(14), float32(1.2), float32(105)
	weight, mono, truncate, maxLines := Regular, false, false, 0
	v := newView(func(cx *Cx) Element {
		box := Div().ID("styled").Column().Width(width).FontSize(fontSize).FontWeight(weight).LineHeight(lineHeight)
		if mono {
			box.Mono()
		}
		text, rich := Text(plain).ID("plain").MaxLines(maxLines), Rich(spans...).ID("rich").MaxLines(maxLines)
		if truncate {
			text.Truncate()
			rich.Truncate()
		}
		return Div().ID("root").Column().AlignItems(Start).
			Child(box.Child(text, rich), Text("theme font").ID("theme"))
	})
	h := NewHeadless(v, HeadlessOptions{Width: 500, Height: 500, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)
	for _, mutate := range []func(){
		func() { plain = "a longer label with words wrapping across several lines" },
		func() { spans = []TextSpan{Span("first ").FontSize(28), Span("second").Italic().Bold()} },
		func() { spans = []TextSpan{Span("first ").Mono(), Span("second").FontSize(22)} },
		func() { fontSize = 19 },
		func() { weight = Bold },
		func() { mono = true },
		func() { lineHeight = 1.8 },
		func() { maxLines = 2 },
		func() { truncate = true },
		func() { truncate, width = false, 180 },
		func() { plain = "first\nsecond\n" },
	} {
		update(h, v, mutate)
		noErrors(t, h)
	}
	for _, scale := range []float32{1.25, 2, 1} {
		h.Resize(500, 500, scale)
		noErrors(t, h)
	}
	h.Run(func(a *App) {
		theme := LightTheme()
		theme.FontSize = 20
		a.SetTheme(theme)
	})
	noErrors(t, h)
}

func TestIncrementalLayoutFieldMeasurements(t *testing.T) {
	value, area, single := "one", "area", "single"
	rows, maxRows, areaRows := 1, 5, 2
	width, fontSize, lineHeight := float32(120), float32(14), float32(1.2)
	v := newView(func(cx *Cx) Element {
		return Div().ID("root").Column().AlignItems(Start).Child(
			Editor("editor", value).OnChange(func(_ *Cx, s string) { value = s }).Rows(rows).MaxRows(maxRows).Width(width).FontSize(fontSize).LineHeight(lineHeight),
			TextArea("area", area).OnChange(func(_ *Cx, s string) { area = s }).Rows(areaRows).Width(width).FontSize(fontSize).LineHeight(lineHeight),
			TextField("field", single).OnChange(func(_ *Cx, s string) { single = s }).Width(width).FontSize(fontSize))
	})
	h := NewHeadless(v, HeadlessOptions{Width: 400, Height: 600, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)
	height := func() float32 { return h.Find("root/editor").Bounds[3] }
	one := height()
	h.Focus("root/editor")
	h.Type("\ntwo\nthree\n")
	noErrors(t, h)
	if height() <= one {
		t.Fatalf("editor failed to grow after committed editing: %v <= %v", height(), one)
	}
	update(h, v, func() { value = "one" })
	// Paint synchronizes the bound value into edit state; the next layout
	// must see that state even when neither view nor element changed.
	h.do(func() { h.w.markDirty() })
	noErrors(t, h)
	one = height()
	var savedText string
	var savedCaret, savedAnchor int
	h.do(func() {
		ed := h.w.fieldEdit(h.w.presented.byID.get("root/editor"))
		savedText, savedCaret, savedAnchor = ed.text, ed.caret, ed.anchor
		ed.text, ed.caret, ed.anchor = "one\ntwo\nthree", 13, 13
		h.w.markDirty()
	})
	noErrors(t, h)
	if height() <= one {
		t.Fatal("focused editor did not measure its editing state")
	}
	h.Focus("root/field")
	noErrors(t, h)
	if height() != one {
		t.Fatalf("unfocused editor did not measure its bound value: %v != %v", height(), one)
	}
	// Restore the committed edit state before checking preedit.
	h.do(func() {
		ed := h.w.fieldEdit(h.w.presented.byID.get("root/editor"))
		ed.text, ed.caret, ed.anchor = savedText, savedCaret, savedAnchor
	})
	h.Focus("root/editor")
	h.do(func() { h.w.preeditInput("candidate\ntext", len("candidate")) })
	noErrors(t, h)
	if value != "one" || height() != one {
		t.Fatal("preedit changed committed text or the committed-text row count")
	}
	h.do(func() { h.w.preeditInput("", 0) })
	for _, mutate := range []func(){
		func() { rows, maxRows, areaRows = 2, 6, 4 },
		func() { fontSize, lineHeight = 18, 1.7 },
		func() { value, area = strings.Repeat("word ", 30), "new area\ncontent" },
		func() { width = 220 },
		func() { rows, maxRows = 1, 2 },
	} {
		update(h, v, mutate)
		noErrors(t, h)
	}
	h.Resize(400, 600, 1.5)
	noErrors(t, h)
}

func TestIncrementalLayoutImageIconCanvas(t *testing.T) {
	img := NewImage(image.NewRGBA(image.Rect(0, 0, 20, 30)))
	fontSize, canvasWidth, canvasHeight := float32(16), float32(70), float32(25)
	hidden := false
	var painted Size
	v := newView(func(cx *Cx) Element {
		return Div().ID("root").Column().AlignItems(Start).FontSize(fontSize).Child(
			Div().ID("content").Column().AlignItems(Start).Hidden(hidden).Child(
				Image(img).ID("image"), Icon(IconCheck).ID("icon"),
				Canvas(func(p *Painter) {
					painted.Width, painted.Height = p.Size()
					p.FillRect(0, 0, painted.Width, painted.Height, RGB(0x336699))
				}).ID("canvas").Width(canvasWidth).Height(canvasHeight)))
	})
	h := NewHeadless(v, HeadlessOptions{Width: 400, Height: 300, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)
	imageBounds := func() [4]float32 { return h.Find("root/content/image").Bounds }
	old := imageBounds()
	// The cached Image element still points at img, so no Render occurs.
	h.do(func() { img.Update(image.NewRGBA(image.Rect(0, 0, 45, 15))); h.w.markDirty() })
	noErrors(t, h)
	if got := imageBounds(); got[2] != 45 || got[3] != 15 || got == old {
		t.Fatalf("image dimensions were not remeasured: %v", got)
	}
	update(h, v, func() { fontSize, canvasWidth, canvasHeight = 27, 100, 40 })
	noErrors(t, h)
	if got := h.Find("root/content/icon").Bounds; got[2] != 27 || got[3] != 27 {
		t.Fatalf("icon did not inherit its new measurement: %v", got)
	}
	if painted != (Size{100, 40}) {
		t.Fatalf("Canvas received stale dimensions: %v", painted)
	}
	update(h, v, func() { hidden = true })
	noErrors(t, h)
	update(h, v, func() { hidden = false })
	noErrors(t, h)
}

func TestIncrementalLayoutVariableListViews(t *testing.T) {
	type row struct {
		id   int
		text string
		view View
	}
	items := make([]*row, 30)
	for i := range items {
		r := &row{id: i, text: fmt.Sprintf("row %d words wrapping at its width", i)}
		r.view = newView(func(cx *Cx) Element { return Div().ID("body").Padding(3).Child(Text(r.text)) })
		items[i] = r
	}
	width := float32(220)
	v := newView(func(cx *Cx) Element {
		return Div().ID("root").Column().SizeFull().Child(
			List("list", Slice(items, func(r *row) string { return fmt.Sprint(r.id) }),
				func(cx *Cx, r *row, _ int) Element { return Embed(r.view) }).EstimatedRowHeight(30).Width(width).Grow(1))
	})
	h := NewHeadless(v, HeadlessOptions{Width: 400, Height: 220, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)
	update(h, items[0].view, func() { items[0].text = strings.Repeat("a longer changed row ", 6) })
	noErrors(t, h)
	if err := h.Scroll("root/list", 83); err != nil {
		t.Fatal(err)
	}
	noErrors(t, h)
	update(h, v, func() { width = 140 })
	noErrors(t, h)
	update(h, v, func() { slices.Reverse(items) })
	noErrors(t, h)
	h.do(func() { (&Cx{w: h.w, view: v}).ScrollToIndex("root/list", 15, ScrollOptions{}) })
	noErrors(t, h)
	h.Resize(450, 270, 1.5)
	noErrors(t, h)
}

func TestPresentedUnroundedSizeExcludesOverlays(t *testing.T) {
	h := headless(t, newView(func(*Cx) Element {
		return Div().ID("anchor").Width(40.25).Height(30).
			Child(Anchored(Div().ID("overlay").Width(14.5).Height(12)))
	}))
	h.do(func() {
		w := h.w
		anchor, overlay := w.presentedNode("anchor"), w.presentedNode("anchor/overlay")
		if anchor == nil || overlay == nil {
			t.Error("missing anchor or presented overlay")
			return
		}
		if size, ok := w.presentedUnroundedSize(anchor); !ok || size.Width != 40.25 {
			t.Errorf("main layout width = %g, available = %t; want 40.25, true", size.Width, ok)
		}
		if size, ok := w.presentedUnroundedSize(overlay); ok {
			t.Errorf("overlay unexpectedly returned a main-tree size: %+v", size)
		}
	})
	noErrors(t, h)
}

func TestIncrementalLayoutLayerHandles(t *testing.T) {
	mainText, layerText := "main", "first layer"
	v := newView(func(cx *Cx) Element {
		return Div().ID("root").Column().Child(Text(mainText).ID("main"),
			Div().ID("anchor").Width(100).Height(25).Child(
				Anchored(Div().Column().Child(Text(layerText).ID("first"))),
				Anchored(Div().Column().Child(Button("second", "Second layer"))).Position(180, 70),
				Anchored(Div().ID("named").Child(Text("Third layer"))).Position(350, 70)))
	})
	h := NewHeadless(v, HeadlessOptions{Width: 600, Height: 300, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)
	ids := map[string]layout.NodeID{}
	var roots []layout.NodeID
	h.do(func() {
		for _, id := range []string{"root/anchor/first", "root/anchor/second", "root/anchor/named"} {
			ids[id] = h.w.presented.byID.get(id).lid
		}
		for _, n := range h.w.presented.root.children[1:] {
			roots = append(roots, n.lid)
		}
	})
	check := func() {
		t.Helper()
		noErrors(t, h)
		h.do(func() {
			layers := h.w.presented.root.children[1:]
			if len(layers) != 3 {
				t.Errorf("got %d layer roots, want 3", len(layers))
				return
			}
			seen := map[layout.NodeID]bool{}
			for i, n := range layers {
				if n.layer == nil || n.lid != roots[i] || seen[n.lid] {
					t.Errorf("layer %d lost its distinct stable handle: got %d, want %d", i, n.lid, roots[i])
				}
				seen[n.lid] = true
			}
			for id, want := range ids {
				if n := h.w.presented.byID.get(id); n == nil || n.lid != want {
					t.Errorf("layer node %q lost its stable handle %d", id, want)
				}
			}
		})
	}
	check()
	h.do(func() { h.w.markDirty() })
	check()
	update(h, v, func() { mainText = "main\nwith another line" })
	check()
	update(h, v, func() { layerText = "a wider replacement for the first layer" })
	check()
}

func TestIncrementalWebViewStateStyleRunsOnce(t *testing.T) {
	t.Setenv("AMBI_VERIFY_INCREMENTAL", "")
	run := func(verify bool) int {
		calls := 0
		v := newView(func(cx *Cx) Element {
			return Div().Child(WebView("web").Width(200).Height(100).
				HoverStyle(func(s *Style) { calls++; s.Background(RGB(0x336699)) }))
		})
		h := NewHeadless(v, HeadlessOptions{Width: 300, Height: 200, verifyIncremental: verify})
		defer h.Close()
		if err := h.Hover("web"); err != nil {
			t.Fatal(err)
		}
		noErrors(t, h)
		return calls
	}
	if control, verified := run(false), run(true); control != 1 || verified != control {
		t.Fatalf("WebView hover style calls: control=%d verified=%d, want 1 each", control, verified)
	}
}

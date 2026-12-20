package ui

import (
	"bytes"
	"fmt"
	"image/color"

	"errors"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/linuxsong/ambi/internal/scene"
	"github.com/linuxsong/ambi/internal/text"
)

func TestScreenshotPixels(t *testing.T) {
	v := newView(func(cx *Cx) Element {
		return Div().Padding(20).Child(
			Div().ID("box").Size(40).Background(RGB(0xff0000)).Radius(8).Border(4, RGB(0x0000ff))).
			Child(Text("Hi").FontSize(32).TextColor(Black))
	})
	h := NewHeadless(v, HeadlessOptions{Width: 200, Height: 100, Scale: 2})
	defer h.Close()
	img, err := h.Screenshot()
	if errors.Is(err, ErrNoRenderer) {
		t.Skip(err)
	}
	if err != nil {
		t.Fatal(err)
	}
	saveFailedVMScreenshot(t, "", img)
	if img.Bounds() != image.Rect(0, 0, 400, 200) {
		t.Fatalf("bounds %v", img.Bounds())
	}
	at := func(x, y int) [3]uint8 {
		c := img.RGBAAt(x, y)
		return [3]uint8{c.R, c.G, c.B}
	}
	// Box spans logical 20..60 => physical 40..120; border 4 => 8 physical px.
	if got := at(80, 80); got != [3]uint8{255, 0, 0} {
		t.Errorf("box center = %v", got)
	}
	if got := at(44, 80); got != [3]uint8{0, 0, 255} {
		t.Errorf("box border = %v", got)
	}
	if got := at(40, 40); got[0] == 255 && got[2] == 0 {
		t.Errorf("rounded corner should not be fully red: %v", got)
	}
	bg := LightTheme().Background
	want := [3]uint8{uint8(bg.R*255 + 0.5), uint8(bg.G*255 + 0.5), uint8(bg.B*255 + 0.5)}
	if got := at(5, 5); got != want {
		t.Errorf("background = %v want %v", got, want)
	}
	// Text glyphs leave dark pixels to the right of the box.
	dark := 0
	for y := 40; y < 160; y++ {
		for x := 130; x < 300; x++ {
			if c := img.RGBAAt(x, y); c.R < 80 && c.G < 80 && c.B < 80 {
				dark++
			}
		}
	}
	if dark < 50 {
		t.Errorf("text not rendered: %d dark pixels", dark)
	}
}

func TestScreenshotEffects(t *testing.T) {
	// A 2x2 checker image scaled to 40x40: top-left red, top-right green.
	src := image.NewRGBA(image.Rect(0, 0, 2, 2))
	src.Pix = []uint8{255, 0, 0, 255, 0, 255, 0, 255, 0, 0, 255, 255, 255, 255, 0, 255}
	img := NewImage(src)
	v := newView(func(cx *Cx) Element {
		return Div().Row().Gap(40).Padding(30).
			Child(Div().ID("card").Size(60).Background(White).Radius(8).Shadow(shadowLgPreset)).
			Child(Div().ID("clip").Size(60).Radius(30).OverflowHidden().
				Child(Div().Size(60).Background(RGB(0x00aa00)))).
			Child(Image(img).Width(40).Label("checker"))
	})
	h := NewHeadless(v, HeadlessOptions{Width: 300, Height: 140})
	defer h.Close()
	var alt string
	h.Tree().Walk(func(n *SemNode) {
		if n.Role == "image" {
			alt = n.Label
		}
	})
	if alt != "checker" {
		t.Fatalf("image semantics %q", alt)
	}
	shot, err := h.Screenshot()
	if errors.Is(err, ErrNoRenderer) {
		t.Skip(err)
	}
	if err != nil {
		t.Fatal(err)
	}
	at := func(x, y int) [3]uint8 { c := shot.RGBAAt(x, y); return [3]uint8{c.R, c.G, c.B} }
	bg := at(2, 2)
	// Shadow: below the card (card spans 30..90) is darker than the background.
	if below := at(60, 100); below[0] >= bg[0] {
		t.Errorf("no shadow below card: %v vs %v", below, bg)
	}
	// Rounded clip: corner of the 60px circle shows background, center green.
	if c := at(130+30, 60); c != [3]uint8{0, 170, 0} {
		t.Errorf("clip center = %v", c)
	}
	if c := at(132, 32); c[1] == 170 && c[0] == 0 {
		t.Errorf("clip corner not masked: %v", c)
	}
	// Image at x=230..270, y=30..70 (aspect ratio kept).
	if c := at(236, 36); c[0] < 200 || c[1] > 60 {
		t.Errorf("image top-left = %v", c)
	}
	if c := at(264, 36); c[1] < 200 || c[0] > 60 {
		t.Errorf("image top-right = %v", c)
	}
}

func TestFitRect(t *testing.T) {
	box := Rect{10, 10, 40, 40}
	for _, c := range []struct {
		fit  ObjectFit
		want Rect
	}{
		{FitFill, box},
		{FitContain, Rect{10, 20, 40, 20}},
		{FitCover, Rect{-10, 10, 80, 40}},
	} {
		if got := fitRect(box, 4, 2, c.fit); got != c.want {
			t.Errorf("fit %d: %v, want %v", c.fit, got, c.want)
		}
	}
}

func TestScreenshotImageFit(t *testing.T) {
	// 4x2 image, columns blue, red, green, blue.
	src := image.NewRGBA(image.Rect(0, 0, 4, 2))
	cols := [][4]uint8{{0, 0, 255, 255}, {255, 0, 0, 255}, {0, 255, 0, 255}, {0, 0, 255, 255}}
	for y := 0; y < 2; y++ {
		for x := 0; x < 4; x++ {
			copy(src.Pix[src.PixOffset(x, y):], cols[x][:])
		}
	}
	img := NewImage(src)
	v := newView(func(cx *Cx) Element {
		return Div().Row().Gap(10).Padding(10).AlignItems(Start).
			Child(Image(img).Size(40)).
			Child(Image(img).Size(40).Fit(FitCover).Radius(6)).
			Child(Image(img).Size(40).Fit(FitContain))
	})
	h := NewHeadless(v, HeadlessOptions{Width: 200, Height: 80})
	defer h.Close()
	shot, err := h.Screenshot()
	if errors.Is(err, ErrNoRenderer) {
		t.Skip(err)
	}
	if err != nil {
		t.Fatal(err)
	}
	at := func(x, y int) [3]uint8 { c := shot.RGBAAt(x, y); return [3]uint8{c.R, c.G, c.B} }
	bg := at(2, 2)
	// Fill: the blue first column shows at the left edge.
	if c := at(13, 30); c[2] < 200 {
		t.Errorf("fill left = %v", c)
	}
	// Cover (box 60..100): 80px wide, centered, so red and green columns
	// fill the box and the blue ones are cropped.
	if c := at(70, 30); c[0] < 200 || c[2] > 60 {
		t.Errorf("cover left = %v", c)
	}
	if c := at(90, 30); c[1] < 200 || c[2] > 60 {
		t.Errorf("cover right = %v", c)
	}
	// Contain (box 110..150): 40x20 centered vertically, bars above.
	if c := at(130, 13); c != bg {
		t.Errorf("contain bar = %v, want background %v", c, bg)
	}
	if c := at(113, 30); c[2] < 200 {
		t.Errorf("contain image = %v", c)
	}
}

func TestScreenshotIcons(t *testing.T) {
	names := []IconName{IconCheck, IconChevronDown, IconChevronUp, IconChevronLeft, IconChevronRight, IconClose, IconPlus, IconMinus, IconSearch}
	v := newView(func(cx *Cx) Element {
		row := Div().Row().Gap(8).Padding(8).FontSize(16).TextColor(RGB(0xcc0000))
		for _, n := range names {
			row.Child(Icon(n))
		}
		return Div().Column().Child(row).
			Child(Div().Row().Gap(12).Padding(8).
				Child(Checkbox("c", true).Label("Done")).
				Child(SelectStrings("s", []string{"One", "Two"}).SelectedKey("One").Width(120)))
	})
	h := NewHeadless(v, HeadlessOptions{Width: 260, Height: 80, Scale: 2})
	defer h.Close()
	if n := h.Find("s"); n == nil {
		t.Fatal("select missing")
	}
	shot, err := h.Screenshot()
	if errors.Is(err, ErrNoRenderer) {
		t.Skip(err)
	}
	if err != nil {
		t.Fatal(err)
	}
	if dir := os.Getenv("AMBI_SCREENSHOT_DIR"); dir != "" {
		f, _ := os.Create(filepath.Join(dir, "icons.png"))
		png.Encode(f, shot)
		f.Close()
	}
	// Each 16px icon (32 physical px, 24px apart) has red ink.
	for i := range names {
		x0, red := (8+24*i)*2, 0
		for y := 16; y < 48; y++ {
			for x := x0; x < x0+32; x++ {
				if c := shot.RGBAAt(x, y); c.R > 150 && c.G < 100 {
					red++
				}
			}
		}
		if red < 20 {
			t.Errorf("icon %d: %d red pixels", names[i], red)
		}
	}
}

func TestScreenshotIconsBuiltInGrid(t *testing.T) {
	// Plain constants equal their shape index (TestIconBuiltInLimitAndStaticBoxingBounds).
	var names []IconName
	for v := 1; v < text.BuiltInIconCount(); v++ {
		names = append(names, IconName(v))
	}
	const cols = 10
	rows := (len(names) + cols - 1) / cols
	v := newView(func(cx *Cx) Element {
		grid := Div().Column().Gap(8).Padding(8).FontSize(16).TextColor(RGB(0xcc0000))
		for start := 0; start < len(names); start += cols {
			row := Div().Row().Gap(8)
			for _, n := range names[start:min(start+cols, len(names))] {
				row.Child(Icon(n))
			}
			grid.Child(row)
		}
		return grid
	})
	h := NewHeadless(v, HeadlessOptions{Width: 260, Height: float32(16 + rows*24), Scale: 2})
	defer h.Close()
	shot, err := h.Screenshot()
	if errors.Is(err, ErrNoRenderer) {
		t.Skip(err)
	}
	if err != nil {
		t.Fatal(err)
	}
	if dir := os.Getenv("AMBI_SCREENSHOT_DIR"); dir != "" {
		f, _ := os.Create(filepath.Join(dir, "icons-grid.png"))
		png.Encode(f, shot)
		f.Close()
	}
	for i, n := range names {
		col, row := i%cols, i/cols
		x0, y0, red := (8+24*col)*2, (8+24*row)*2, 0
		for y := y0; y < y0+32; y++ {
			for x := x0; x < x0+32; x++ {
				if c := shot.RGBAAt(x, y); c.R > 150 && c.G < 100 {
					red++
				}
			}
		}
		if red < 20 {
			t.Errorf("icon %d (grid %d,%d): %d red pixels", n, col, row, red)
		}
	}
}

// Emoji from a color font are drawn in color, whatever the text color.
func TestScreenshotColorEmoji(t *testing.T) {
	v := newView(func(cx *Cx) Element {
		return Div().Padding(10).Child(Text("😀😀").FontSize(32).TextColor(Black))
	})
	h := NewHeadless(v, HeadlessOptions{Width: 120, Height: 60, SystemFonts: true})
	defer h.Close()
	var color bool
	h.do(func() {
		p := h.app.fonts.Layout("😀", text.Style{Size: 32}, text.LayoutOptions{})
		color = len(p.Lines) == 1 && h.app.fonts.IsColorFace(p.Lines[0].Glyphs[0].Face)
	})
	if !color {
		if os.Getenv("AMBI_VM_SCREENSHOTS") != "" {
			if shot, err := h.Screenshot(); err == nil {
				saveFailedVMScreenshot(t, "", shot)
			}
			t.Fatal("the Windows VM did not select Segoe UI Emoji")
		}
		t.Skip("no color emoji font on this system")
	}
	shot, err := h.Screenshot()
	if errors.Is(err, ErrNoRenderer) {
		t.Skip(err)
	}
	if err != nil {
		t.Fatal(err)
	}
	saveFailedVMScreenshot(t, "", shot)
	yellow := 0
	for y := 0; y < 60; y++ {
		for x := 0; x < 120; x++ {
			if c := shot.RGBAAt(x, y); c.R > 200 && c.G > 150 && c.B < 100 {
				yellow++
			}
		}
	}
	if yellow < 100 {
		t.Fatalf("%d yellow pixels; emoji not drawn in color", yellow)
	}
}

// An emoji between glyphs is drawn between them: text adds glyphs a line at
// a time, but not across an emoji.
func TestColorEmojiDrawingOrder(t *testing.T) {
	v := newView(func(cx *Cx) Element {
		return Div().Padding(10).Child(Text("a😀b").FontSize(32).TextColor(Black))
	})
	h := NewHeadless(v, HeadlessOptions{Width: 160, Height: 60, SystemFonts: true})
	defer h.Close()
	var glyphs []text.Glyph
	var format text.ColorFormat
	h.do(func() {
		p := h.app.fonts.Layout("a😀b", text.Style{Size: 32}, text.LayoutOptions{})
		glyphs = p.Lines[0].Glyphs
		if len(glyphs) == 3 {
			format = h.app.fonts.ColorFormat(glyphs[1].Face)
		}
	})
	if len(glyphs) != 3 {
		t.Fatalf("layout produced %d glyphs, want three", len(glyphs))
	}
	if format == text.NoColor {
		t.Skip("no color emoji font on this system")
	}
	sc := sceneOf(h)
	var kinds []scene.CmdKind
	for _, c := range sc.Cmds {
		if c.Kind == scene.CmdGlyphs || c.Kind == scene.CmdImages {
			kinds = append(kinds, c.Kind)
		}
	}
	if format == text.ColorLayers {
		e := glyphs[1]
		layers := h.app.fonts.GlyphLayers(e.Face, e.ID)
		if len(layers) < 2 || len(sc.Glyphs) != len(layers)+2 || !slices.Equal(kinds, []scene.CmdKind{scene.CmdGlyphs}) {
			t.Fatalf("colors: %d layers, %d scene glyphs, commands %v", len(layers), len(sc.Glyphs), kinds)
		}
		if sc.Glyphs[0].Key.Glyph != glyphs[0].ID || sc.Glyphs[len(sc.Glyphs)-1].Key.Glyph != glyphs[2].ID {
			t.Error("color layers were not drawn between the letters")
		}
		for i, layer := range layers {
			g := sc.Glyphs[i+1]
			if g.Key.Face != e.Face || g.Key.Glyph != uint32(layer.Glyph) || g.Color != layer.Color(scene.Color(Black)) {
				t.Errorf("layer %d: scene glyph %+v", i, g)
			}
		}
	} else if want := []scene.CmdKind{scene.CmdGlyphs, scene.CmdImages, scene.CmdGlyphs}; !slices.Equal(kinds, want) {
		t.Fatalf("glyph and image commands %v, want %v", kinds, want)
	}
}

func saveFailedVMScreenshot(t *testing.T, suffix string, img image.Image) {
	t.Helper()
	dir := os.Getenv("AMBI_VM_SCREENSHOTS")
	if dir == "" {
		return
	}
	t.Cleanup(func() {
		if !t.Failed() {
			return
		}
		path := filepath.Join(dir, t.Name()+suffix+".png")
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Error(err)
			return
		}
		out, err := os.Create(path)
		if err != nil {
			t.Error(err)
			return
		}
		if err := png.Encode(out, img); err != nil {
			t.Error(err)
		}
		if err := out.Close(); err != nil {
			t.Error(err)
		}
		t.Logf("screenshot: %s", path)
	})
}

func TestScreenshotRichText(t *testing.T) {
	v := newView(func(cx *Cx) Element {
		return Div().Padding(10).Child(Rich(
			Span("MMMM").TextColor(RGB(0xdd0000)).Bold(),
			Span("MMMM").TextColor(RGB(0x0000dd)).Underline(),
		).ID("r").FontSize(24))
	})
	h := NewHeadless(v, HeadlessOptions{Width: 240, Height: 60})
	defer h.Close()
	if n := h.Find("r"); n == nil || n.Label != "MMMMMMMM" {
		t.Fatalf("rich text node %+v", n)
	}
	shot, err := h.Screenshot()
	if errors.Is(err, ErrNoRenderer) {
		t.Skip(err)
	}
	if err != nil {
		t.Fatal(err)
	}
	red, blue, blueRows := 0, 0, map[int]int{}
	for y := 0; y < 60; y++ {
		for x := 0; x < 240; x++ {
			c := shot.RGBAAt(x, y)
			switch {
			case c.R > 150 && c.G < 80 && c.B < 80:
				red++
			case c.B > 150 && c.R < 80 && c.G < 80:
				blue++
				blueRows[y]++
			}
		}
	}
	// The underline is one long blue row below the glyphs.
	longest := 0
	for _, n := range blueRows {
		longest = max(longest, n)
	}
	if red < 100 || blue < 100 || longest < 50 {
		t.Fatalf("red %d blue %d longest blue row %d", red, blue, longest)
	}
}

// Mixed sizes share a baseline, italics slant and a hovered link is drawn
// in the accent color and underlined.
func TestScreenshotRichSizesItalicLink(t *testing.T) {
	red, green := RGB(0xdd0000), RGB(0x00aa00)
	v := newView(func(cx *Cx) Element {
		return Div().Column().Gap(10).Padding(10).
			Child(Rich(Span("HH").FontSize(48).TextColor(red), Span("HH").TextColor(Black)).ID("sizes")).
			Child(Rich(Span("IIII").Italic().TextColor(green)).ID("italic").FontSize(40)).
			Child(Rich(Span("go "), Span("link here").Link(func(*Cx) {})).ID("link").FontSize(20))
	})
	h := NewHeadless(v, HeadlessOptions{Width: 300, Height: 200})
	defer h.Close()
	if err := h.Hover("link/link0"); err != nil {
		t.Fatal(err)
	}
	shot, err := h.Screenshot()
	if errors.Is(err, ErrNoRenderer) {
		t.Skip(err)
	}
	if err != nil {
		t.Fatal(err)
	}
	if dir := os.Getenv("AMBI_SCREENSHOT_DIR"); dir != "" {
		f, _ := os.Create(filepath.Join(dir, "rich.png"))
		png.Encode(f, shot)
		f.Close()
	}
	type ink struct{ x0, y0, x1, y1, n int }
	scan := func(b []float32, match func(r, g, b uint8) bool) ink {
		k := ink{x0: 1 << 30, y0: 1 << 30, x1: -1, y1: -1}
		for y := int(b[1]); y < int(b[1]+b[3]); y++ {
			for x := int(b[0]); x < int(b[0]+b[2]); x++ {
				c := shot.RGBAAt(x, y)
				if match(c.R, c.G, c.B) {
					k.x0, k.y0, k.x1, k.y1, k.n = min(k.x0, x), min(k.y0, y), max(k.x1, x), max(k.y1, y), k.n+1
				}
			}
		}
		return k
	}
	sb := h.Find("sizes").Bounds
	big := scan(sb[:], func(r, g, b uint8) bool { return r > 150 && g < 90 && b < 90 })
	small := scan(sb[:], func(r, g, b uint8) bool { return r < 60 && g < 60 && b < 60 })
	if big.n < 100 || small.n < 50 {
		t.Fatalf("sizes not drawn: big %d small %d", big.n, small.n)
	}
	if bh, sh := big.y1-big.y0, small.y1-small.y0; float32(bh) < 2.5*float32(sh) || abs(big.y1-small.y1) > 1 {
		t.Fatalf("big H %d px (bottom %d), small H %d px (bottom %d): want 48/14 size ratio on one baseline", bh, big.y1, sh, small.y1)
	}

	ib := h.Find("italic").Bounds
	isGreen := func(r, g, b uint8) bool { return g > 120 && r < 90 && b < 90 }
	it := scan(ib[:], isGreen)
	rowCenter := func(y int) float64 {
		var sum, n float64
		for x := it.x0; x <= it.x1; x++ {
			if c := shot.RGBAAt(x, y); isGreen(c.R, c.G, c.B) {
				sum, n = sum+float64(x), n+1
			}
		}
		return sum / n
	}
	if it.n < 50 {
		t.Fatalf("italic not drawn: %d", it.n)
	}
	if slant := rowCenter(it.y0+1) - rowCenter(it.y1-1); slant < 3 {
		t.Fatalf("italic slant %.1f px over %d rows", slant, it.y1-it.y0)
	}

	lb := h.Find("link/link0").Bounds
	// The accent (and its hover shade) is blue; the antialiased underline
	// blends it with the background.
	isAccent := func(r, g, b uint8) bool { return b > 150 && r < 130 && int(b)-int(r) > 60 }
	link := scan(lb[:], isAccent)
	longest := 0
	for y := link.y0; y <= link.y1; y++ {
		run := 0
		for x := int(lb[0]); x < int(lb[0]+lb[2]); x++ {
			if c := shot.RGBAAt(x, y); isAccent(c.R, c.G, c.B) {
				run++
			}
		}
		longest = max(longest, run)
	}
	if link.n < 50 || float32(longest) < lb[2]*0.8 {
		t.Fatalf("link: %d accent pixels, longest row %d of %v (want an underline)", link.n, longest, lb[2])
	}
	pb := h.Find("link").Bounds
	plain := scan([]float32{pb[0], pb[1], lb[0] - pb[0], pb[3]}, isAccent)
	if plain.n > 0 {
		t.Fatalf("%d accent pixels outside the link", plain.n)
	}
}

func abs(v int) int {
	if v < 0 {
		return -v
	}
	return v
}

func TestImageSourceDensity(t *testing.T) {
	src := image.NewRGBA(image.Rect(0, 0, 4, 2))
	for y := range 2 {
		for x := range 4 {
			src.SetRGBA(x, y, color.RGBA{R: uint8(20 + x*50), G: uint8(25 + y*180), A: 255})
		}
	}
	var encoded bytes.Buffer
	if err := png.Encode(&encoded, src); err != nil {
		t.Fatal(err)
	}
	source := ImageBytes(encoded.Bytes()).WithScale(2)
	for _, scale := range []float32{1, 2} {
		t.Run(fmt.Sprint(scale), func(t *testing.T) {
			view := newView(func(*Cx) Element {
				return Div().Padding(4).Column().AlignItems(Start).Child(ImageFromSource(source).ID("density"))
			})
			h := NewHeadless(view, HeadlessOptions{Width: 50, Height: 32, Scale: scale})
			t.Cleanup(h.Close)
			n := h.Find("density")
			if n == nil || n.Bounds != [4]float32{4, 4, 2, 1} {
				t.Fatalf("density layout = %+v, want (4,4) 2x1", n)
			}
			if scale == 2 {
				t.Run("screenshot", func(t *testing.T) {
					shot, err := h.Screenshot()
					if errors.Is(err, ErrNoRenderer) {
						t.Skip(err)
					}
					if err != nil {
						t.Fatal(err)
					}
					for y := range 2 {
						for x := range 4 {
							if got, want := shot.RGBAAt(8+x, 8+y), src.RGBAAt(x, y); got != want {
								t.Errorf("pixel (%d, %d) = %v, want %v", x, y, got, want)
							}
						}
					}
				})
			}
		})
	}
}

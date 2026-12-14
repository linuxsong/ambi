package main

import (
	"fmt"
	"image"
	"image/color"
	"math"

	"github.com/linuxsong/ambi/ui"
)

// canvasPage shows custom drawing with ui.Canvas: strokes with every join,
// cap and dash style, filled and stroked geometric shapes, gradient strokes,
// arcs, gradient fills, images with source crop/nearest/live update, text and a
// crosshair that follows the pointer.
type canvasPage struct {
	values  []float32
	hover   bool    // the pointer is over the chart
	hx, hy  float32 // pointer position in the chart
	width   float32 // chart width at the last move
	wx, wy  float32 // pointer position in the window, for the tooltip
	atlas   *ui.ImageData
	palette int
}

func makeGalleryAtlas(palette int) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, 8, 8))
	quads := [4]color.RGBA{
		{R: 224, G: 72, B: 64, A: 255},
		{R: 38, G: 162, B: 105, A: 255},
		{R: 53, G: 132, B: 228, A: 255},
		{R: 245, G: 194, B: 17, A: 255},
	}
	if palette%2 == 1 {
		quads = [4]color.RGBA{
			{R: 145, G: 65, B: 172, A: 255},
			{R: 230, G: 97, B: 0, A: 255},
			{R: 28, G: 113, B: 216, A: 255},
			{R: 46, G: 194, B: 126, A: 255},
		}
	}
	// Fill four 4x4 quadrants with a 2x2 pixel checkerboard embedded in the bottom-right corner.
	for y := range 8 {
		for x := range 8 {
			q := (y/4)*2 + (x / 4)
			c := quads[q]
			if q == 3 {
				if ((x-4)^(y-4))&1 == 0 {
					c = color.RGBA{R: 24, G: 24, B: 28, A: 255}
				} else {
					c = color.RGBA{R: 245, G: 245, B: 248, A: 255}
				}
			}
			img.SetRGBA(x, y, c)
		}
	}
	return img
}

func newCanvasPage() *canvasPage {
	p := &canvasPage{atlas: ui.NewImage(makeGalleryAtlas(0))}
	for i := range 120 {
		x := float64(i) / 119
		p.values = append(p.values, float32(0.5+0.3*math.Sin(x*9)+0.12*math.Sin(x*31)))
	}
	return p
}

func (p *canvasPage) Render(cx *ui.Cx) ui.Element {
	th := cx.Theme()
	card := func(title string, children ...ui.Element) *ui.DivElement {
		return ui.Div().Column().Gap(10).Padding(16).Background(th.Surface).Border(1, th.Border).Radius(10).
			Child(ui.Text(title).TextRole(ui.TextRoleHeadline)).Child(children...)
	}
	status := "Move the pointer over the chart."
	if p.hover {
		i, v := p.sample(p.hx)
		status = fmt.Sprintf("Point %d: %.2f", i, v)
	}
	return ui.Div().ID("canvas").Column().Gap(16).
		Child(card("Strokes, joins and caps", ui.Canvas(func(pt *ui.Painter) { strokes(pt, th) }).ID("strokes").Height(250).WidthFull())).
		Child(card("Hover", p.chart(th), ui.Text(status).ID("status").TextColor(th.TextMuted))).
		Child(card("Shapes and gradient strokes", ui.Canvas(func(pt *ui.Painter) { drawShapesGallery(pt, th) }).ID("shapes").Height(150).WidthFull())).
		Child(card("Images, source crop, nearest & live Update",
			ui.Canvas(func(pt *ui.Painter) { drawImagesGallery(pt, p.atlas, th) }).ID("images").Height(96).WidthFull(),
			ui.Div().Row().Gap(8).Child(
				ui.Button("swap-atlas", "Swap atlas palette (ImageData.Update)").OnClick(func(*ui.Cx) {
					p.palette++
					p.atlas.Update(makeGalleryAtlas(p.palette))
				}),
			),
		))
}

// strokes draws a sheet of path features.
func strokes(p *ui.Painter, th *ui.Theme) {
	label := ui.TextStyle{Size: 11, Color: th.TextMuted}
	joins := []struct {
		name string
		join ui.LineJoin
	}{{"Miter", ui.JoinMiter}, {"Round", ui.JoinRound}, {"Bevel", ui.JoinBevel}}
	caps := []struct {
		name string
		cap  ui.LineCap
	}{{"Butt", ui.CapButt}, {"Round", ui.CapRound}, {"Square", ui.CapSquare}}
	for i, j := range joins {
		x := float32(10 + i*80)
		p.DrawText(x, 14, j.name+" join", label)
		path := ui.NewPath().MoveTo(x+4, 70).LineTo(x+22, 26).LineTo(x+40, 70).LineTo(x+58, 34)
		p.StrokePath(path, ui.Stroke{Width: 8, Join: j.join}, th.Accent)
	}
	for i, c := range caps {
		y := float32(104 + i*22)
		p.DrawText(10, y+4, c.name, label)
		p.StrokePath(ui.NewPath().MoveTo(70, y).LineTo(200, y), ui.Stroke{Width: 8, Cap: c.cap}, th.Accent)
		p.StrokeLine(70, y-8, 70, y+8, ui.Stroke{}, th.Danger) // the end points
		p.StrokeLine(200, y-8, 200, y+8, ui.Stroke{}, th.Danger)
	}
	p.DrawText(10, 182, "Dashes", label)
	p.StrokePath(ui.NewPath().MoveTo(70, 178).LineTo(230, 178), ui.Stroke{Width: 2, Dash: []float32{8, 4}}, th.Text)
	p.StrokePath(ui.NewPath().MoveTo(70, 192).LineTo(230, 192), ui.Stroke{Width: 3, Dash: []float32{0, 8}, Cap: ui.CapRound}, th.Text)
	p.StrokeLine(70, 206, 230, 206, ui.Stroke{Width: 1, Dash: []float32{12, 4, 2, 4}}, th.Text)
	p.DrawText(10, 238, "Hairline 0.5 px, 1 px and 3 px", label)
	for i, w := range []float32{0.5, 1, 3} {
		x := float32(214 + i*8)
		p.StrokePath(ui.NewPath().MoveTo(x, 222).LineTo(x+12, 242), ui.Stroke{Width: w}, th.Text)
	}

	// Arcs: a ring, a pie and a donut slice.
	cx, cy := float32(310), float32(120)
	p.StrokeCircle(cx, cy, 40, ui.Stroke{Width: 6}, th.Border)
	p.StrokePath(ui.NewPath().Arc(cx, cy, 40, -math.Pi/2, math.Pi*0.7), ui.Stroke{Width: 6, Cap: ui.CapRound}, th.Accent)
	p.DrawText(cx, cy, "70%", ui.TextStyle{Size: 16, Bold: true, Align: ui.Center, Baseline: ui.BaselineMiddle})
	colors := []ui.Color{th.Accent, th.Danger, ui.RGB(0x1f9d72), ui.RGB(0xd9822b)}
	shares := []float32{0.4, 0.25, 0.2, 0.15}
	a := float32(-math.Pi / 2)
	px, py := float32(420), float32(120)
	for i, s := range shares {
		b := a + s*2*math.Pi
		p.FillPath(ui.NewPath().MoveTo(px, py).Arc(px, py, 40, a, b).Close(), colors[i])
		a = b
	}
	p.FillCircle(px, py, 18, th.Surface) // a donut: the surface color on top
	p.DrawText(310, 182, "Arc", ui.TextStyle{Size: 11, Color: th.TextMuted, Align: ui.Center})
	p.DrawText(420, 182, "Pie", ui.TextStyle{Size: 11, Color: th.TextMuted, Align: ui.Center})

	// A gradient-filled area under a curve.
	w, _ := p.Size()
	left, right := float32(480), max(w-10, 560)
	mid := (left + right) / 2
	area := ui.NewPath().MoveTo(left, 200).
		CubicTo(left+40, 110, mid-40, 210, mid, 150).
		QuadTo(mid+50, 70, right, 110).LineTo(right, 230).LineTo(left, 230).Close()
	p.FillPath(area, ui.LinearGradient(0, 80, 0, 230,
		ui.Stop(0, th.Accent.WithAlpha(0.6)), ui.Stop(0.6, ui.RGB(0x1f9d72).WithAlpha(0.3)), ui.Stop(1, th.Accent.WithAlpha(0))))
	p.DrawText(left, 14, "Gradient fill", label)
}

// drawShapesGallery demonstrates the unified Fill*/Stroke* shape verbs and
// multi-stop linear/radial gradient strokes.
func drawShapesGallery(p *ui.Painter, th *ui.Theme) {
	label := ui.TextStyle{Size: 11, Color: th.TextMuted}
	teal := ui.RGB(0x1f9d72)
	amber := ui.RGB(0xd9822b)

	// Rectangles & rounded rectangles (fill + stroke fast paths + JoinRound).
	p.FillRect(12, 16, 48, 36, th.Accent.WithAlpha(0.25))
	p.StrokeRect(12, 16, 48, 36, ui.Stroke{Width: 3, Join: ui.JoinMiter}, th.Accent)
	p.DrawText(36, 70, "Rect", ui.TextStyle{Size: 11, Color: th.TextMuted, Align: ui.Center})

	p.FillRoundedRect(76, 16, 56, 36, 10, teal.WithAlpha(0.25))
	p.StrokeRoundedRect(76, 16, 56, 36, 10, ui.Stroke{Width: 3}, teal)
	p.DrawText(104, 70, "Rounded", ui.TextStyle{Size: 11, Color: th.TextMuted, Align: ui.Center})

	// Circle & anisotropic ellipse.
	p.FillCircle(174, 34, 18, amber.WithAlpha(0.25))
	p.StrokeCircle(174, 34, 18, ui.Stroke{Width: 3}, amber)
	p.DrawText(174, 70, "Circle", ui.TextStyle{Size: 11, Color: th.TextMuted, Align: ui.Center})

	p.FillEllipse(254, 34, 36, 18, th.Danger.WithAlpha(0.25))
	p.StrokeEllipse(254, 34, 36, 18, ui.Stroke{Width: 3}, th.Danger)
	p.DrawText(254, 70, "Ellipse", ui.TextStyle{Size: 11, Color: th.TextMuted, Align: ui.Center})

	// Gradient-stroked rounded rectangle and radial-gradient stroked ring.
	linStroke := ui.LinearGradient(316, 16, 408, 52,
		ui.Stop(0, th.Accent), ui.Stop(0.5, teal), ui.Stop(1, amber))
	p.StrokeRoundedRect(316, 16, 92, 36, 10, ui.Stroke{Width: 4}, linStroke)
	p.DrawText(362, 70, "Linear stroke", ui.TextStyle{Size: 11, Color: th.TextMuted, Align: ui.Center})

	radStroke := ui.RadialGradient(460, 34, 24,
		ui.Stop(0, amber), ui.Stop(0.5, th.Danger), ui.Stop(1, th.Accent))
	p.StrokeCircle(460, 34, 18, ui.Stroke{Width: 5}, radStroke)
	p.DrawText(460, 70, "Radial stroke", ui.TextStyle{Size: 11, Color: th.TextMuted, Align: ui.Center})

	// Even-odd fill vs clipped gradient wave.
	ring := ui.NewPath().
		MoveTo(28, 92).LineTo(76, 92).LineTo(76, 134).LineTo(28, 134).Close().
		MoveTo(40, 102).LineTo(40, 124).LineTo(64, 124).LineTo(64, 102).Close()
	p.FillPathEvenOdd(ring, th.Accent.WithAlpha(0.8))
	p.DrawText(52, 144, "Even-odd", ui.TextStyle{Size: 11, Color: th.TextMuted, Align: ui.Center})

	p.ClipRect(116, 88, 360, 56, func() {
		wave := ui.NewPath().MoveTo(116, 124).
			CubicTo(190, 82, 260, 148, 336, 108).
			QuadTo(400, 78, 476, 122)
		p.StrokePath(wave, ui.Stroke{Width: 5, Cap: ui.CapRound},
			ui.LinearGradient(116, 0, 476, 0, ui.Stop(0, th.Accent), ui.Stop(0.5, teal), ui.Stop(1, th.Danger)))
	})
	p.DrawText(116, 144, "ClipRect + gradient curve", label)
}

func drawImagesGallery(p *ui.Painter, atlas *ui.ImageData, th *ui.Theme) {
	label := ui.TextStyle{Size: 11, Color: th.TextMuted, Align: ui.Center}
	// Full 8x8 atlas with FilterNearest.
	p.DrawImage(atlas, ui.Rect{X: 16, Y: 10, Width: 56, Height: 56}, ui.DrawImageOptions{Filter: ui.FilterNearest})
	p.DrawText(44, 84, "Full atlas", label)

	// Top-left solid quadrant magnified under FilterLinear (zero bleed from neighbors).
	p.DrawImage(atlas, ui.Rect{X: 100, Y: 10, Width: 56, Height: 56}, ui.DrawImageOptions{
		Source: ui.Rect{X: 0, Y: 0, Width: 4, Height: 4},
	})
	p.DrawText(128, 84, "Source crop", label)

	// Bottom-right checkerboard quadrant with FilterNearest (crisp pixels).
	p.DrawImage(atlas, ui.Rect{X: 184, Y: 10, Width: 56, Height: 56}, ui.DrawImageOptions{
		Source: ui.Rect{X: 4, Y: 4, Width: 4, Height: 4},
		Filter: ui.FilterNearest,
	})
	p.DrawText(212, 84, "Nearest subrect", label)

	// Mirrored and rotated subrect on the GPU affine path.
	p.Save()
	p.Translate(296, 38)
	p.Rotate(math.Pi / 8)
	p.Scale(-1, 1)
	p.DrawImage(atlas, ui.Rect{X: -24, Y: -24, Width: 48, Height: 48}, ui.DrawImageOptions{
		Source: ui.Rect{X: 0, Y: 0, Width: 8, Height: 4},
		Filter: ui.FilterNearest,
	})
	p.Restore()
	p.DrawText(296, 84, "Mirror + rotate", label)
}

// chart draws a line chart with a crosshair that follows the pointer and
// a tooltip in a PassThrough layer, which does not take the hover away.
func (p *canvasPage) chart(th *ui.Theme) *ui.DivElement {
	c := ui.Canvas(func(pt *ui.Painter) {
		w, h := pt.Size()
		for i := 1; i < 4; i++ {
			y := h * float32(i) / 4
			pt.StrokeLine(0, y, w, y, ui.Stroke{Dash: []float32{3, 3}}, th.Border)
		}
		line := ui.NewPath()
		for i, v := range p.values {
			x, y := p.point(i, v, w, h)
			if i == 0 {
				line.MoveTo(x, y)
			} else {
				line.LineTo(x, y)
			}
		}
		area := ui.NewPath()
		for i, v := range p.values {
			x, y := p.point(i, v, w, h)
			if i == 0 {
				area.MoveTo(x, h)
			}
			area.LineTo(x, y)
		}
		area.LineTo(w, h).Close()
		pt.FillPath(area, ui.LinearGradient(0, 0, 0, h, ui.Stop(0, th.Accent.WithAlpha(0.35)), ui.Stop(1, th.Accent.WithAlpha(0))))
		pt.StrokePath(line, ui.Stroke{Width: 2, Join: ui.JoinRound}, th.Accent)
		if p.hover {
			i, v := p.sample(p.hx)
			x, y := p.point(i, v, w, h)
			pt.StrokeLine(x, 0, x, h, ui.Stroke{}, th.TextMuted)
			pt.StrokeLine(0, p.hy, w, p.hy, ui.Stroke{}, th.Border)
			pt.FillCircle(x, y, 5, th.Surface)
			pt.FillCircle(x, y, 3.5, th.Accent)
		}
	}).ID("chart").Height(180).WidthFull().
		OnPointerMove(func(cx *ui.Cx, e ui.PointerEvent) bool {
			p.hover, p.hx, p.hy, p.wx, p.wy, p.width = true, e.LocalX, e.LocalY, e.X, e.Y, e.Width
			return true
		}).
		OnPointerLeave(func(cx *ui.Cx, _ ui.PointerEvent) { p.hover = false })
	if p.hover {
		i, v := p.sample(p.hx)
		tip := ui.Div().ID("tip").Column().PaddingX(8).PaddingY(4).Radius(6).Background(th.Text).TextColor(th.Background).TextRole(ui.TextRoleCaption).
			Child(ui.Text(fmt.Sprintf("#%d", i)).Bold()).
			Child(ui.Text(fmt.Sprintf("%.2f", v)))
		c.Child(ui.Anchored(tip).Position(p.wx+12, p.wy+12).PassThrough())
	}
	return c
}

// point maps sample i with value v to chart coordinates.
func (p *canvasPage) point(i int, v, w, h float32) (x, y float32) {
	return w * float32(i) / float32(len(p.values)-1), h - v*h
}

// sample returns the sample nearest to chart x.
func (p *canvasPage) sample(x float32) (int, float32) {
	n := len(p.values)
	i := int(math.Round(float64(x / max(p.width, 1) * float32(n-1))))
	i = max(0, min(n-1, i))
	return i, p.values[i]
}

package ui

import (
	"math"

	"github.com/linuxsong/ambi/internal/scene"
	"github.com/linuxsong/ambi/internal/text"
)

// addTextUnderline draws the portion of a line covered by glyphs, excluding
// synthetic ellipsis glyphs at the visual end of the paragraph. A Rich run
// uses its own color and size, but its pattern starts at the line's start.
func addTextUnderline(sc *scene.Scene, line *text.Line, glyphs []text.Glyph, x, baseline, k float32, style UnderlineStyle, color scene.Color) {
	for len(glyphs) != 0 && glyphs[0].Cluster >= line.End {
		glyphs = glyphs[1:]
	}
	for len(glyphs) != 0 && glyphs[len(glyphs)-1].Cluster >= line.End {
		glyphs = glyphs[:len(glyphs)-1]
	}
	if len(glyphs) == 0 {
		return
	}
	left, right := line.GlyphLeft, line.GlyphRight
	if len(glyphs) != len(line.Glyphs) {
		left, right = glyphs[0].X, glyphs[0].X
		for _, g := range glyphs {
			left, right = min(left, g.X), max(right, g.X, g.X+g.Advance)
		}
	}
	size := k * glyphs[0].Size
	y, thick := baseline+0.12*size, max(1, size/14)
	x0, x1 := x+k*left, x+k*right
	if style == UnderlineSolid {
		sc.AddQuad(scene.Quad{Bounds: scene.Rect{X: x0, Y: y, W: x1 - x0, H: thick}, Fill: color})
		return
	}
	if style == UnderlineDotted || style == UnderlineDashed {
		start := x + k*line.GlyphLeft
		if line.RightToLeft {
			start = x + k*line.GlyphRight
		}
		addUnderlinePattern(sc, x0, x1, y, thick, start, line.RightToLeft, style, color)
	}
}

// addUnderlinePattern snaps to pixels after the scene transform. It begins
// with the first mark that can reach the clip, so an offscreen line's width
// does not determine how many quads are attempted.
func addUnderlinePattern(sc *scene.Scene, x0, x1, y, thick, start float32, rtl bool, style UnderlineStyle, color scene.Color) {
	clip := sc.CurrentClip()
	if clip.Empty() {
		return
	}
	tr := sc.Transform()
	clip = tr.Rect(clip)
	scale, offset := float64(tr.Scale), float64(tr.X)
	left := math.Ceil(float64(x0)*scale + offset)
	right := math.Floor(float64(x1)*scale + offset)
	yPixel := math.Round(float64(y)*scale + float64(tr.Y))
	unit := max(1, math.Round(float64(thick)*scale))
	begin, end := max(left, float64(clip.X)), min(right, float64(clip.X+clip.W))
	if begin >= end || yPixel+unit <= float64(clip.Y) || yPixel >= float64(clip.Y+clip.H) {
		return
	}
	mark, period := unit, 2*unit
	if style == UnderlineDashed {
		mark, period = 3*unit, 5*unit
	}
	origin := math.Ceil(float64(start)*scale + offset)
	if rtl {
		origin = math.Floor(float64(start)*scale+offset) - mark
	}
	y, thick = float32((yPixel-float64(tr.Y))/scale), float32(unit/scale)
	for x := origin + math.Floor((begin-origin)/period)*period; x < end; x += period {
		lo, hi := max(x, left), min(x+mark, right)
		if hi <= lo {
			continue
		}
		sc.AddQuad(scene.Quad{Bounds: scene.Rect{
			X: float32((lo - offset) / scale), Y: y,
			W: float32((hi - lo) / scale), H: thick,
		}, Fill: color})
	}
}

package widgets

import "github.com/linuxsong/ambi/core"

func checkmarkCanvas(size float32) core.Element {
	st := core.NewStyle().Width(size).Height(size).Shrink(0).Build()
	c := core.Canvas(func(p *core.Painter) {
		sz := p.Size()
		w, h := sz.Width, sz.Height
		path := core.NewPath().
			MoveTo(w*0.22, h*0.52).
			LineTo(w*0.42, h*0.74).
			LineTo(w*0.78, h*0.28)
		stroke := core.Stroke{
			Width: max(float32(1.6), w*0.14),
			Cap:   core.CapRound,
			Join:  core.JoinRound,
		}
		p.StrokePath(path, stroke, p.TextColor().Color())
	}).Style(st)
	return core.WithSemantics(hiddenSem, core.IgnorePointer(c))
}

func minusDashCanvas(size float32) core.Element {
	st := core.NewStyle().Width(size).Height(size).Shrink(0).Build()
	c := core.Canvas(func(p *core.Painter) {
		sz := p.Size()
		w, h := sz.Width, sz.Height
		stroke := core.Stroke{
			Width: max(float32(1.8), h*0.14),
			Cap:   core.CapRound,
		}
		p.StrokeLine(w*0.24, h*0.5, w*0.76, h*0.5, stroke, p.TextColor().Color())
	}).Style(st)
	return core.WithSemantics(hiddenSem, core.IgnorePointer(c))
}

func radioDotCanvas(size float32) core.Element {
	st := core.NewStyle().Width(size).Height(size).Shrink(0).Build()
	c := core.Canvas(func(p *core.Painter) {
		sz := p.Size()
		d := min(sz.Width, sz.Height)
		p.FillCircle(sz.Width/2, sz.Height/2, d*0.22, p.TextColor().Color())
	}).Style(st)
	return core.WithSemantics(hiddenSem, core.IgnorePointer(c))
}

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

func infoGlyphCanvas(size float32) core.Element {
	st := core.NewStyle().Width(size).Height(size).Shrink(0).Build()
	c := core.Canvas(func(p *core.Painter) {
		sz := p.Size()
		w, h := sz.Width, sz.Height
		d := min(w, h)
		col := p.TextColor().Color()
		stroke := core.Stroke{
			Width: max(float32(1.4), d*0.095),
			Cap:   core.CapRound,
		}
		p.StrokeCircle(w*0.5, h*0.5, d*0.40, stroke, col)
		p.FillCircle(w*0.5, h*0.32, max(float32(0.9), d*0.065), col)
		p.StrokeLine(w*0.5, h*0.47, w*0.5, h*0.70, stroke, col)
	}).Style(st)
	return core.WithSemantics(hiddenSem, core.IgnorePointer(c))
}

func warningGlyphCanvas(size float32) core.Element {
	st := core.NewStyle().Width(size).Height(size).Shrink(0).Build()
	c := core.Canvas(func(p *core.Painter) {
		sz := p.Size()
		w, h := sz.Width, sz.Height
		d := min(w, h)
		col := p.TextColor().Color()
		stroke := core.Stroke{
			Width: max(float32(1.4), d*0.095),
			Cap:   core.CapRound,
			Join:  core.JoinRound,
		}
		path := core.NewPath().
			MoveTo(w*0.50, h*0.14).
			LineTo(w*0.88, h*0.82).
			LineTo(w*0.12, h*0.82).
			Close()
		p.StrokePath(path, stroke, col)
		p.StrokeLine(w*0.50, h*0.40, w*0.50, h*0.59, stroke, col)
		p.FillCircle(w*0.50, h*0.71, max(float32(0.9), d*0.065), col)
	}).Style(st)
	return core.WithSemantics(hiddenSem, core.IgnorePointer(c))
}

func errorGlyphCanvas(size float32) core.Element {
	st := core.NewStyle().Width(size).Height(size).Shrink(0).Build()
	c := core.Canvas(func(p *core.Painter) {
		sz := p.Size()
		w, h := sz.Width, sz.Height
		d := min(w, h)
		col := p.TextColor().Color()
		stroke := core.Stroke{
			Width: max(float32(1.4), d*0.095),
			Cap:   core.CapRound,
		}
		p.StrokeCircle(w*0.5, h*0.5, d*0.40, stroke, col)
		p.StrokeLine(w*0.35, h*0.35, w*0.65, h*0.65, stroke, col)
		p.StrokeLine(w*0.65, h*0.35, w*0.35, h*0.65, stroke, col)
	}).Style(st)
	return core.WithSemantics(hiddenSem, core.IgnorePointer(c))
}

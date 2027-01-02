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

func searchIconCanvas(size float32) core.Element {
	st := core.NewStyle().Width(size).Height(size).Shrink(0).Build()
	c := core.Canvas(func(p *core.Painter) {
		sz := p.Size()
		w, h := sz.Width, sz.Height
		stroke := core.Stroke{
			Width: max(float32(1.4), w*0.1),
			Cap:   core.CapRound,
		}
		color := p.TextColor().Color()
		p.StrokeCircle(w*0.43, h*0.43, min(w, h)*0.27, stroke, color)
		p.StrokeLine(w*0.64, h*0.64, w*0.82, h*0.82, stroke, color)
	}).Style(st)
	return core.WithSemantics(hiddenSem, core.IgnorePointer(c))
}

func clearIconCanvas(size float32) core.Element {
	st := core.NewStyle().Width(size).Height(size).Shrink(0).Build()
	c := core.Canvas(func(p *core.Painter) {
		sz := p.Size()
		w, h := sz.Width, sz.Height
		stroke := core.Stroke{
			Width: max(float32(1.4), w*0.1),
			Cap:   core.CapRound,
		}
		color := p.TextColor().Color()
		p.StrokeLine(w*0.3, h*0.3, w*0.7, h*0.7, stroke, color)
		p.StrokeLine(w*0.7, h*0.3, w*0.3, h*0.7, stroke, color)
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
			MoveTo(w*0.50, h*0.12).
			LineTo(w*0.88, h*0.86).
			LineTo(w*0.12, h*0.86).
			Close()
		p.StrokePath(path, stroke, col)
		p.StrokeLine(w*0.50, h*0.38, w*0.50, h*0.56, stroke, col)
		p.FillCircle(w*0.50, h*0.70, max(float32(0.9), d*0.065), col)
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

func eyeIconCanvas(size float32) core.Element {
	st := core.NewStyle().Width(size).Height(size).Shrink(0).Build()
	c := core.Canvas(func(p *core.Painter) {
		sz := p.Size()
		w, h := sz.Width, sz.Height
		d := min(w, h)
		col := p.TextColor().Color()
		stroke := core.Stroke{
			Width: max(float32(1.3), d*0.095),
			Cap:   core.CapRound,
			Join:  core.JoinRound,
		}
		outline := core.NewPath().
			MoveTo(w*0.12, h*0.50).
			QuadTo(w*0.50, h*0.14, w*0.88, h*0.50).
			QuadTo(w*0.50, h*0.86, w*0.12, h*0.50).
			Close()
		p.StrokePath(outline, stroke, col)
		p.StrokeCircle(w*0.50, h*0.50, d*0.15, stroke, col)
	}).Style(st)
	return core.WithSemantics(hiddenSem, core.IgnorePointer(c))
}

func eyeOffIconCanvas(size float32) core.Element {
	st := core.NewStyle().Width(size).Height(size).Shrink(0).Build()
	c := core.Canvas(func(p *core.Painter) {
		sz := p.Size()
		w, h := sz.Width, sz.Height
		d := min(w, h)
		col := p.TextColor().Color()
		stroke := core.Stroke{
			Width: max(float32(1.3), d*0.095),
			Cap:   core.CapRound,
			Join:  core.JoinRound,
		}
		outline := core.NewPath().
			MoveTo(w*0.12, h*0.50).
			QuadTo(w*0.50, h*0.14, w*0.88, h*0.50).
			QuadTo(w*0.50, h*0.86, w*0.12, h*0.50).
			Close()
		p.StrokePath(outline, stroke, col)
		p.StrokeCircle(w*0.50, h*0.50, d*0.15, stroke, col)
		p.StrokeLine(w*0.18, h*0.18, w*0.82, h*0.82, stroke, col)
	}).Style(st)
	return core.WithSemantics(hiddenSem, core.IgnorePointer(c))
}

func chevronUpCanvas(size float32) core.Element {
	st := core.NewStyle().Width(size).Height(size).Shrink(0).Build()
	c := core.Canvas(func(p *core.Painter) {
		sz := p.Size()
		w, h := sz.Width, sz.Height
		d := min(w, h)
		path := core.NewPath().
			MoveTo(w*0.20, h*0.66).
			LineTo(w*0.50, h*0.34).
			LineTo(w*0.80, h*0.66)
		stroke := core.Stroke{
			Width: max(float32(1.3), d*0.14),
			Cap:   core.CapRound,
			Join:  core.JoinRound,
		}
		p.StrokePath(path, stroke, p.TextColor().Color())
	}).Style(st)
	return core.WithSemantics(hiddenSem, core.IgnorePointer(c))
}

func chevronDownCanvas(size float32) core.Element {
	st := core.NewStyle().Width(size).Height(size).Shrink(0).Build()
	c := core.Canvas(func(p *core.Painter) {
		sz := p.Size()
		w, h := sz.Width, sz.Height
		d := min(w, h)
		path := core.NewPath().
			MoveTo(w*0.20, h*0.34).
			LineTo(w*0.50, h*0.66).
			LineTo(w*0.80, h*0.34)
		stroke := core.Stroke{
			Width: max(float32(1.3), d*0.14),
			Cap:   core.CapRound,
			Join:  core.JoinRound,
		}
		p.StrokePath(path, stroke, p.TextColor().Color())
	}).Style(st)
	return core.WithSemantics(hiddenSem, core.IgnorePointer(c))
}

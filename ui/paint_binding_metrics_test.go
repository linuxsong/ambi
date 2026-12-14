//go:build ambi_metrics

package ui

import (
	"testing"
)

func TestPaintBindingMetrics(t *testing.T) {
	var c Value[Color]
	var op Value[float32]
	c.Set(RGB(0x112233))
	op.Set(1.0)

	root := newView(func(cx *Cx) Element {
		return Div().ID("root").Column().Size(200).Child(
			Div().Height(20).BackgroundFrom(&c),
			Div().Height(20).BackgroundFrom(&c),
			Div().OpacityFrom(&op).Child(Button("btn", "Go")),
		)
	})
	h := NewHeadless(root, HeadlessOptions{Width: 200, Height: 200})
	defer h.Close()
	noErrors(t, h)

	var rec *metricsRecorder
	h.do(func() { rec = h.w.enableMetrics() })

	// Color change: repaint only, Built == 0, PaintBindings == 3.
	h.do(func() { c.Set(RGB(0x334455)) })
	noErrors(t, h)
	m := oneFrameMetric(t, h, rec)
	if !m.Repainted || m.Built != 0 || m.PaintBindings != 3 {
		t.Fatalf("color binding metric = %+v, want Repainted=true Built=0 PaintBindings=3", m)
	}

	// Non-zero opacity change stays repaint-only.
	h.do(func() { op.Set(0.5) })
	noErrors(t, h)
	m = oneFrameMetric(t, h, rec)
	if !m.Repainted || m.Built != 0 || m.PaintBindings != 3 {
		t.Fatalf("opacity(0.5) metric = %+v, want Repainted=true Built=0 PaintBindings=3", m)
	}

	// Crossing 0 on semantic button triggers full build fallback with attribution.
	h.do(func() { op.Set(0) })
	noErrors(t, h)
	m = oneFrameMetric(t, h, rec)
	if m.Repainted || m.Fallback == fallbackNone {
		t.Fatalf("opacity(0) semantic fallback metric = %+v, want full build with non-none Fallback", m)
	}
}

//go:build ambi_metrics

package ui

import (
	"strings"
	"testing"
)

type observedMetricCard struct {
	ComponentBase
	value *Value[string]
}

func (c *observedMetricCard) Build(cx *Cx) Element { return Text(c.value.Get(cx)) }

func TestObservableRunCauses(t *testing.T) {
	var viewValue, cardValue Value[string]
	card := &observedMetricCard{value: &cardValue}
	root := newView(func(cx *Cx) Element {
		return Div().ID("root").Child(Text(viewValue.Get(cx)), card)
	})
	h := headless(t, root)
	var recorder *metricsRecorder
	h.do(func() { recorder = h.w.enableMetrics() })
	h.do(func() { cardValue.Set("card") })
	got := runsOf(h, recorder)
	if want := `component *ui.observedMetricCard "root" value-set:` + valueCauseID(&cardValue.source) + " 1/0"; got != want {
		t.Errorf("component runs %q, want %q", got, want)
	}
	h.do(func() { viewValue.Set("view") })
	got = runsOf(h, recorder)
	if want := `view "" value-set:` + valueCauseID(&viewValue.source) + " 1/0"; !strings.Contains(got, want) {
		t.Errorf("view runs %q, want %q", got, want)
	}
	noErrors(t, h)
}

type windowMetricComp struct {
	ComponentBase
	Observed
}

func (c *windowMetricComp) Build(cx *Cx) Element {
	return Text(cx.WindowState().String() + ":" + map[bool]string{true: "1", false: "0"}[cx.WindowActive()])
}

type plainWindowMetricComp struct {
	ComponentBase
}

func (c *plainWindowMetricComp) Build(cx *Cx) Element {
	return Text(cx.WindowState().String() + ":" + map[bool]string{true: "1", false: "0"}[cx.WindowActive()])
}

func TestWindowStateAndActiveMetrics(t *testing.T) {
	var badgeColor *Derived[Color]
	paintRoot := newView(func(cx *Cx) Element {
		if badgeColor == nil {
			activeSrc := cx.Window().WindowActiveSource()
			badgeColor = Derive(func(at ReadContext) Color {
				if activeSrc.Get(at) {
					return RGB(0x224466)
				}
				return RGB(0x112233)
			})
		}
		return Div().ID("badge").Width(32).Height(16).BackgroundFrom(badgeColor)
	})
	hp := headless(t, paintRoot)
	var paintRec *metricsRecorder
	hp.do(func() { paintRec = hp.w.enableMetrics() })
	hp.SetWindowActive(true)
	pm := oneFrameMetric(t, hp, paintRec)
	if !pm.Repainted || pm.ColorRepaint || pm.Built != 0 || pm.Placed != 0 || pm.PaintBindings != 1 || pm.DerivedComputes != 1 {
		t.Fatalf("expected 0-build repaint on WindowActiveSource change, got %+v", pm)
	}
	noErrors(t, hp)

	comp := &windowMetricComp{}
	plainComp := &plainWindowMetricComp{}
	subView := newView(func(cx *Cx) Element {
		return Text(cx.WindowState().String())
	})
	root := newView(func(cx *Cx) Element {
		return Div().ID("root").Child(
			Div().ID("sub-box").Child(Embed(subView)),
			comp,
			Div().ID("plain-box").Child(plainComp),
		)
	})
	h := headless(t, root)
	var rec *metricsRecorder
	h.do(func() { rec = h.w.enableMetrics() })
	h.SetWindowState(WindowStateMaximized)
	got := runsOf(h, rec)
	if !strings.Contains(got, `view "root/sub-box" window-state 1/0`) {
		t.Errorf("expected subView window-state cause, got %q", got)
	}
	if !strings.Contains(got, `component *ui.skipSlot "root" window-state 1/0`) {
		t.Errorf("expected Observed component window-state cause, got %q", got)
	}
	if !strings.Contains(got, `component *ui.plainWindowMetricComp "root/plain-box" window-state 1/0`) {
		t.Errorf("expected plain component window-state cause, got %q", got)
	}
	if strings.Contains(got, `view "root" `) {
		t.Errorf("unexpected root re-render on window-state change: %q", got)
	}

	h.SetWindowActive(true)
	got = runsOf(h, rec)
	if !strings.Contains(got, `component *ui.skipSlot "root" window-active 1/0`) {
		t.Errorf("expected Observed component window-active cause, got %q", got)
	}
	if !strings.Contains(got, `component *ui.plainWindowMetricComp "root/plain-box" window-active 1/0`) {
		t.Errorf("expected plain component window-active cause, got %q", got)
	}
	if strings.Contains(got, `view "root"`) {
		t.Errorf("unexpected view re-render on window-active change: %q", got)
	}
	noErrors(t, h)
}

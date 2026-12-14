//go:build ambi_metrics

package ui

import (
	"fmt"
	"testing"
	"time"
)

func TestStateRepaintSkipsFullFramePhases(t *testing.T) {
	for _, tc := range []struct{ manual, text bool }{{false, false}, {true, false}, {false, true}, {true, true}} {
		manual := tc.manual
		t.Run(fmt.Sprint("manual-clock-", manual, "-text-", tc.text), func(t *testing.T) {
			root := newView(func(cx *Cx) Element {
				button := Button("button", "Button")
				if tc.text {
					// Freeze background/border values so this button changes only
					// its inherited label color, including default transitions.
					button.Background(White).Border(1, Black).TextColor(Black).
						HoverStyle(func(s *Style) { s.Background(White).BorderColor(Black).TextColor(RGB(0xcc2255)) })
				}
				return Div().ID("root").Child(button)
			})
			h := NewHeadless(root, HeadlessOptions{ManualClock: manual, verifyIncremental: true})
			defer h.Close()
			noErrors(t, h)
			var recorder *metricsRecorder
			h.do(func() { recorder = h.w.enableMetrics() })
			check := func() {
				t.Helper()
				assertStateRepaint(t, h, true)
				m := oneFrameMetric(t, h, recorder)
				if !m.ColorRepaint || !m.Repainted || m.Fallback != fallbackNone || m.Painted == 0 || m.Built != 0 || m.Reused != 0 || m.BuildPasses != 0 ||
					m.Computes != 0 || m.Placed != 0 || m.Summarized != 0 || m.SemanticNodes != 0 || m.SemanticsBuilds != 0 ||
					m.LayoutSlots != 0 || m.CommitStates != 0 || m.CommitViews != 0 || m.CommitComponentViews != 0 ||
					m.CommitComponents != 0 || m.CommitKeyed != 0 {
					t.Fatalf("pure color frame did not skip full-frame work: %+v", m)
				}
			}
			if err := h.Hover("root/button"); err != nil {
				t.Fatal(err)
			}
			check()
			if manual {
				for range 8 {
					h.Advance(16 * time.Millisecond)
					check()
				}
			}
		})
	}
}

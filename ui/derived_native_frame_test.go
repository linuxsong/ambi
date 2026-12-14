package ui

import (
	"fmt"
	"testing"

	"github.com/linuxsong/ambi/internal/platform"
)

func TestDerivedNativeCutoffAndContentLoss(t *testing.T) {
	for _, tc := range []struct {
		name        string
		contentLost bool
		skipPresent bool
		wantRenders int
	}{
		{name: "derived cutoff"},
		{name: "coalesced content loss", contentLost: true, wantRenders: 1},
		{name: "retry after skipped replay", contentLost: true, skipPresent: true, wantRenders: 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var input Value[int]
			d := Derive(func(at ReadContext) int { return input.Get(at) / 10 })
			h := headless(t, newView(func(cx *Cx) Element {
				return Text(fmt.Sprint(d.Get(cx)))
			}))
			noErrors(t, h)
			h.do(func() {
				w, probe := h.w, &webFrameProbe{} // a platform without Occlusion
				w.plat, w.surface = probe, probe
				defer func() { w.plat, w.surface = nil, nil }()

				before, gen, layouts := w.presented, w.gen, w.layouts
				input.Set(1)
				if probe.requests != 1 || w.needsFrame {
					t.Errorf("derived-only scheduling requested %d frames, needsFrame=%t", probe.requests, w.needsFrame)
				}
				if w.stable() {
					t.Error("the pending derived calculation was reported as stable")
				}
				if tc.skipPresent {
					probe.nextError = errSkipped
				}
				handler := (*platformHandler)(w)
				handler.Frame(platform.FrameInfo{ContentLost: tc.contentLost})

				wantRequests := 1
				if tc.skipPresent {
					if probe.renders != 1 || probe.requests != 2 {
						t.Errorf("skipped replay attempted %d renders and requested %d frames", probe.renders, probe.requests)
					}
					wantRequests = 2
					handler.Frame(platform.FrameInfo{}) // requested retry, no new exposure
				}
				if probe.renders != tc.wantRenders || probe.requests != wantRequests {
					t.Errorf("attempted %d renders and requested %d frames, want %d and %d",
						probe.renders, probe.requests, tc.wantRenders, wantRequests)
				}
				if w.presented != before || w.gen != gen || w.layouts != layouts || w.needsFrame {
					t.Error("equal derived result rebuilt the committed frame")
				}
				if !w.stable() {
					t.Error("the completed stabilization was reported as pending")
				}
			})
			noErrors(t, h)
		})
	}
}

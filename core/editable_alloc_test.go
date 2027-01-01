//go:build !ambi_dev && !race

package core

import (
	"fmt"
	"testing"

	"github.com/linuxsong/ambi/internal/corebridge"
)

func TestPlainEditableSteadyFrameZeroAllocs(t *testing.T) {
	// Not parallel: testing.AllocsPerRun measures heap allocations globally.
	const doc = "plain single line"
	for _, focused := range []bool{false, true} {
		t.Run(fmt.Sprintf("focused=%v", focused), func(t *testing.T) {
			paint := NewState(float32(0.5))
			rootEl := Column(
				EditableText(EditableTextSpec{State: NewTextFieldState(doc), LineLimits: SingleLine()}).ID("field").Style(imeFieldStyle()),
				Div().Style(NewStyle().Width(40).Height(20).Background(ColorSurface).Build()).Paint(PaintBindings{Opacity: paint}),
			)
			hc := newHeadlessCore(corebridge.HeadlessConfig{
				Root: rootEl, Width: 260, Height: 100, Scale: 1, ManualClock: true, VerifyIncrementalSet: true,
			})
			defer hc.Close()
			if focused {
				focusEditableByID(t, hc, "field")
			}
			pipe := hc.win.pipeline
			dim := false
			frame := func() {
				dim = !dim
				if dim {
					paint.Set(0.4)
				} else {
					paint.Set(0.6)
				}
				pipe.runSyncFrame(rootEl, 260, 100, 1)
			}
			for range 5 {
				frame()
			}
			if got := testing.AllocsPerRun(50, frame); got != 0 {
				t.Errorf("steady frame allocs = %v, want 0", got)
			}

			ec := mustLayerNode(t, hc, "field").editableCold()
			env := pipe.textLayoutEnv(ec.textScaleFixed)
			if got := testing.AllocsPerRun(50, func() {
				if proj, breakMap := projectSingleLine(doc, false); proj != doc || breakMap != nil {
					panic("plain projection changed the document")
				}
				ec.ensureSingleLineLayout(pipe.fonts, 1, false, env)
			}); got != 0 {
				t.Errorf("plain layout allocs = %v, want 0", got)
			}
		})
	}
}

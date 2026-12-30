package dev_test

import (
	"testing"

	"github.com/linuxsong/ambi/core"
	"github.com/linuxsong/ambi/dev"
)

type devWindowActiveComp struct {
	build func(*core.Cx) core.Element
}

func (c *devWindowActiveComp) Build(cx *core.Cx) core.Element {
	return c.build(cx)
}

func TestHeadlessWindowActiveAndDivTextInput(t *testing.T) {
	var buildVals []bool
	var effectVals []bool
	var typed []string
	inpRef := core.NewRef()

	h := dev.NewHeadless(core.Mount(func(ic *core.InitContext) *devWindowActiveComp {
		core.Effect(ic, func(cx *core.Cx) func() {
			effectVals = append(effectVals, cx.WindowActive())
			return nil
		})
		return &devWindowActiveComp{
			build: func(cx *core.Cx) core.Element {
				buildVals = append(buildVals, cx.WindowActive())
				return core.Div().ID("inp").Ref(inpRef).Focusable(true).
					Style(core.NewStyle().Width(120).Height(32).Build()).
					OnTextInput(func(_ *core.Cx, text string) {
						typed = append(typed, text)
					})
			},
		}
	}), dev.WithSize(200, 100))
	defer h.Close()

	h.Frame()
	if len(buildVals) == 0 || !buildVals[len(buildVals)-1] {
		t.Fatalf("initial build WindowActive = %v, want true", buildVals)
	}
	if len(effectVals) == 0 || !effectVals[len(effectVals)-1] {
		t.Fatalf("initial effect WindowActive = %v, want true", effectVals)
	}

	h.SetWindowActive(false)
	h.Frame()
	if buildVals[len(buildVals)-1] || effectVals[len(effectVals)-1] {
		t.Fatalf("after SetWindowActive(false): build=%v effect=%v, want false", buildVals, effectVals)
	}

	h.SetWindowActive(true)
	h.Frame()
	if !buildVals[len(buildVals)-1] || !effectVals[len(effectVals)-1] {
		t.Fatalf("after SetWindowActive(true): build=%v effect=%v, want true", buildVals, effectVals)
	}

	h.Focus(inpRef.NodeID())
	h.Frame()
	h.Type("abc")
	h.SendText("!")
	if len(typed) != 4 || typed[0] != "a" || typed[1] != "b" || typed[2] != "c" || typed[3] != "!" {
		t.Fatalf("Type/SendText on Div OnTextInput = %v, want [a b c !]", typed)
	}
}

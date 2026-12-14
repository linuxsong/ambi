package ui

import (
	"fmt"
	"math"
	"testing"
)

func TestMeasureTextMatchesTextElement(t *testing.T) {
	cases := []struct {
		s  string
		st TextStyle
	}{
		{"Hello", TextStyle{}},
		{"p95 latency 12.5 ms", TextStyle{Size: 11}},
		{"GET /api/orders", TextStyle{Size: 13, Bold: true}},
		{"0x1f 0x20", TextStyle{Mono: true}},
		{"服务调用 128 次", TextStyle{Size: 12}},
		{"均值 3.2 ms\n最大 41 ms", TextStyle{Size: 12}},
	}
	styled := func(id string, i int) *TextElement {
		c := cases[i]
		e := Text(c.s).ID(id)
		if c.st.Size > 0 {
			e.FontSize(c.st.Size)
		}
		if c.st.Bold {
			e.Bold()
		}
		if c.st.Mono {
			e.Mono()
		}
		return e
	}
	for _, scale := range []float32{1, 1.5, 2} {
		t.Run(fmt.Sprint(scale), func(t *testing.T) {
			sizes := make([]Size, len(cases))
			v := newView(func(cx *Cx) Element {
				root := Div().ID("root")
				for i, c := range cases {
					m := cx.MeasureText(c.s, c.st)
					sizes[i] = m
					root.Child(
						// At the origin, only the far edges are pixel snapped.
						Div().Absolute().Left(0).Top(0).Child(styled(fmt.Sprint("free", i), i)),
						Div().Absolute().Left(0).Top(0).Width(m.Width).Child(styled(fmt.Sprint("fit", i), i)),
						Div().Absolute().Left(0).Top(0).Width(m.Width-2/scale).Child(styled(fmt.Sprint("narrow", i), i)),
					)
				}
				return root
			})
			h := NewHeadless(v, HeadlessOptions{Width: 800, Height: 600, Scale: scale, verifyIncremental: true})
			defer h.Close()
			noErrors(t, h)
			h.do(func() {
				bounds := func(id string) Rect {
					n := h.w.presented.byID.get("root/" + id)
					if n == nil {
						t.Fatalf("no node %s", id)
					}
					return n.bounds
				}
				for i, c := range cases {
					m := sizes[i]
					free, fit := bounds(fmt.Sprint("free", i)), bounds(fmt.Sprint("fit", i))
					if math.Abs(float64(free.Width-m.Width)) > 1e-3 || math.Abs(float64(free.Height-m.Height)) > 0.5/float64(scale)+1e-3 {
						t.Errorf("%q: Text is %vx%v, MeasureText %vx%v", c.s, free.Width, free.Height, m.Width, m.Height)
					}
					if fit.Height != free.Height {
						t.Errorf("%q: Text in a box of the measured width is %v high, unconstrained %v", c.s, fit.Height, free.Height)
					}
				}
				// The measurement is tight: two physical pixels less wraps.
				if narrow, free := bounds("narrow1"), bounds("free1"); narrow.Height <= free.Height {
					t.Errorf("narrower box: height %v, want more than %v", narrow.Height, free.Height)
				}
			})
		})
	}
}

func TestMeasureTextRendersAgainOnScaleChange(t *testing.T) {
	var measuring, plain int
	var got []Size
	mv := newView(func(cx *Cx) Element {
		measuring++
		got = append(got, cx.MeasureText("Hello", TextStyle{}))
		return Div().ID("m")
	})
	pv := newView(func(cx *Cx) Element {
		plain++
		return Div().ID("p")
	})
	root := newView(func(cx *Cx) Element { return Div().ID("root").Child(Embed(mv), Embed(pv)) })
	h := NewHeadless(root, HeadlessOptions{Width: 400, Height: 300, Scale: 1, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)
	check := func(width, height, scale float32, want int) {
		t.Helper()
		h.Resize(width, height, scale)
		noErrors(t, h)
		if measuring != want || plain != 1 {
			t.Fatalf("renders measuring=%d plain=%d, want %d and 1", measuring, plain, want)
		}
	}
	check(400, 300, 2, 2)
	check(500, 300, 2, 2) // a size-only change keeps the measurement
	check(500, 300, 1, 3)
	if got[0] != got[2] || got[0] == got[1] {
		t.Errorf("sizes at scales 1, 2, 1: %v", got)
	}
}

package chart

import (
	"slices"
	"testing"
	"time"
)

func TestTimeAxisOutsideUnixNano(t *testing.T) {
	for _, year := range []int{1600, 1678, 2262, 2300} {
		a := time.Date(year, 1, 1, 0, 0, 0, 0, time.UTC)
		for _, ts := range [][]time.Time{{a}, {a, a.Add(time.Millisecond)}} {
			c := XY("time").XTime(ts).Layers(AxisBottom().Ticks(5))
			_, p, _ := render(t, c, 300, 100, drawState{index: -1})
			if !slices.Equal(p.xTicks, p.px) || len(p.xTicks) != len(ts) {
				t.Fatalf("%v: ticks %v, points %v", ts, p.xTicks, p.px)
			}
		}
	}
}

func TestAutomaticTickWork(t *testing.T) {
	// Count formatter calls, including rejected candidates, so the bound
	// doesn't depend on the speed of the test machine or the race detector.
	for _, kind := range []string{"number", "time"} {
		t.Run(kind, func(t *testing.T) {
			var first *plot
			const capacity = 2 * (300/labelSpace + 1)
			for _, count := range []int{capacity, capacity + 1, maxTickCount} {
				calls := 0
				label := func() string {
					calls++
					if calls > 300 {
						t.Fatalf("Ticks(%d): too many formatter calls", count)
					}
					return "00:00:00"
				}
				axis := AxisBottom().Ticks(count)
				c := XY("ticks").Padding(0, 0, 0, 0).Layers(axis)
				if kind == "time" {
					c.XTime([]time.Time{t0, t0.Add(100000 * time.Second)})
					axis.TimeFormat(func(time.Time) string { return label() })
				} else {
					c.XValues([]float64{0, 100000})
					axis.Format(func(float64) string { return label() })
				}
				_, p, _ := render(t, c, 300, 100, drawState{index: -1})
				if len(p.xTicks) < 2 || calls < len(p.xTicks) {
					t.Fatalf("Ticks(%d): %v, %d formatter calls", count, p.xTicks, calls)
				}
				t.Logf("Ticks(%d): %d formatter calls, %d ticks", count, calls, len(p.xTicks))
				if first == nil {
					first = p
				} else if !slices.Equal(p.xTicks, first.xTicks) || !slices.Equal(p.xLabels, first.xLabels) {
					t.Fatalf("Ticks(%d): changed ticks %v", count, p.xTicks)
				}
			}
		})
	}
}

func TestExplicitAndSmallTicks(t *testing.T) {
	vs := make([]float64, 200)
	for i := range vs {
		vs[i] = float64(i)
	}
	ts := times(t0, time.Second, len(vs))
	for _, c := range []*XYChart{
		XY("n").XValues(vs).Layers(AxisBottom().Ticks(maxTickCount).TickValues(vs...)),
		XY("t").XTime(ts).Layers(AxisBottom().Ticks(maxTickCount).TickTimes(ts...)),
	} {
		_, p, _ := render(t, c, 300, 100, drawState{index: -1})
		if !slices.Equal(p.xTicks, p.px) || !slices.Contains(p.xLabels, "") {
			t.Fatalf("explicit ticks or label thinning changed: %v", p.xTicks)
		}
	}
	c := XY("small").XValues([]float64{0, 1}).Layers(AxisBottom().Ticks(5))
	_, p, _ := render(t, c, 300, 100, drawState{index: -1})
	if !slices.Equal(p.xLabels, []string{"0", "0.2", "0.4", "0.6", "0.8", "1"}) {
		t.Fatalf("small tick count: %q", p.xLabels)
	}
}

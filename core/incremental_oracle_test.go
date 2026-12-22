package core

import (
	"fmt"
	"math/rand"
	"os"
	"strconv"
	"testing"

	"github.com/linuxsong/ambi/internal/corebridge"
)

type randomChildComp struct {
	tag   string
	count *State[int]
}

func (c *randomChildComp) Build(cx *Cx) Element {
	v := c.count.Get(cx)
	return Text(fmt.Sprintf("%s:%d", c.tag, v))
}

type randomProps struct {
	Label string
	Extra []int
}

type randomPropsComp struct {
	label *Computed[string]
}

func (c *randomPropsComp) Build(cx *Cx) Element {
	return Text("p:" + c.label.Get(cx))
}

func TestIncrementalRandomChanges(t *testing.T) {
	steps := 500
	if raw := os.Getenv("AMBI_INCREMENTAL_STEPS"); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil || parsed <= 0 {
			t.Fatalf("invalid AMBI_INCREMENTAL_STEPS=%q", raw)
		}
		steps = parsed
	}

	rng := rand.New(rand.NewSource(42))
	envKey := NewEnvironmentKey("base")

	showWhen := NewState(true)
	branch := NewState(false)
	useDark := NewState(false)
	useEnv := NewState(false)
	envVal := NewState("e0")
	moveGK := NewState(false)
	failEB := NewState(false)
	propsState := NewCustomState(randomProps{Label: "L0", Extra: []int{1}}, func(a, b randomProps) bool {
		if a.Label != b.Label || len(a.Extra) != len(b.Extra) {
			return false
		}
		for i := range a.Extra {
			if a.Extra[i] != b.Extra[i] {
				return false
			}
		}
		return true
	})
	counter := NewState(0)
	list := NewList("k/0", "k%1", "k2")
	gk := NewGlobalKey()
	nextKey := 3

	dark := DarkTheme()
	light := LightTheme()
	cardStyle := NewStyle().Padding(4).Background(ColorSurface).Border(1, ColorBorder).Build()

	hc := newHeadlessCore(corebridge.HeadlessConfig{
		Root: Func(func(cx *Cx) Element {
			gkNode := GlobalKeyed(gk, Mount(func(*InitContext) *randomChildComp {
				return &randomChildComp{tag: "gk", count: counter}
			}))
			var leftSlot, rightSlot Element
			if moveGK.Get(cx) {
				rightSlot = gkNode
			} else {
				leftSlot = gkNode
			}
			var inner Element = Column(
				WhenFunc(showWhen.Get(cx), func() Element {
					return Text("when-on").Style(cardStyle)
				}),
				IfElseFunc(branch.Get(cx),
					func() Element { return Div(Text("then"), leftSlot).Style(cardStyle) },
					func() Element { return Div(Text("else"), rightSlot).Style(cardStyle) },
				),
				Keyed("frag-ns", Fragment(
					MountWith(propsState.Get(cx), func(_ *InitContext, p ReadSource[randomProps]) *randomPropsComp {
						lbl := NewComputed(func(rc ReadContext) string { return p.Get(rc).Label })
						return &randomPropsComp{label: lbl}
					}),
					Text("env:"+ReadEnvironment(cx, envKey)),
				)),
				EachList(list, func(s string) string { return s }, func(_ *Cx, _ int, item string) Element {
					return Row(Text(item)).Style(cardStyle)
				}),
				ErrorBoundary(
					func(bcx *Cx) Element {
						if failEB.Get(bcx) {
							return Fail(fmt.Errorf("rand-err-%d", counter.Get(bcx)))
						}
						return Text("eb-ok")
					},
					func(err error, _ func()) Element {
						return Text("eb-fb:" + err.Error())
					},
				).ResetKey(failEB.Get(cx)),
			).Style(NewStyle().Gap(2).Build())
			if useEnv.Get(cx) {
				inner = WithEnvironment(envKey, envVal.Get(cx), inner)
			}
			if useDark.Get(cx) {
				inner = WithTheme(dark, inner)
			} else {
				inner = WithTheme(light, inner)
			}
			return inner
		}),
		Width:                640,
		Height:               480,
		Scale:                1,
		VerifyIncremental:    true,
		VerifyIncrementalSet: true,
	})
	defer hc.Close()

	if err := hc.VerifyIncremental(); err != nil {
		t.Fatalf("initial frame oracle mismatch: %v", err)
	}

	for step := range steps {
		hc.Run(func(app any) {
			switch rng.Intn(10) {
			case 0:
				showWhen.Set(rng.Intn(2) == 0)
			case 1:
				branch.Set(rng.Intn(2) == 0)
			case 2:
				useDark.Set(rng.Intn(2) == 0)
			case 3:
				useEnv.Set(rng.Intn(2) == 0)
				envVal.Set(fmt.Sprintf("e%d", rng.Intn(5)))
			case 4:
				moveGK.Set(rng.Intn(2) == 0)
			case 5:
				failEB.Set(rng.Intn(3) == 0)
			case 6:
				counter.Set(counter.Peek() + 1)
			case 7:
				propsState.Set(randomProps{
					Label: fmt.Sprintf("L%d", rng.Intn(3)),
					Extra: []int{step, rng.Intn(10)},
				})
			case 8:
				op := rng.Intn(3)
				n := list.PeekLen()
				switch {
				case op == 0 && n < 8:
					idx := 0
					if n > 0 {
						idx = rng.Intn(n + 1)
					}
					list.Splice(idx, 0, fmt.Sprintf("k/%d%%x", nextKey))
					nextKey++
				case op == 1 && n > 0:
					list.Splice(rng.Intn(n), 1)
				case n > 0:
					list.Set(rng.Intn(n), fmt.Sprintf("k/%d", nextKey))
					nextKey++
				}
			case 9:
				if rng.Intn(2) == 0 {
					app.(*App).SetTheme(dark)
				} else {
					app.(*App).SetTheme(light)
				}
			}
		})
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatalf("step %d oracle mismatch: %v", step, err)
		}
	}
	t.Logf("TestIncrementalRandomChanges passed %d steps", steps)
}

func TestPropsOverridePeekVersionDetectsDrift(t *testing.T) {
	app := NewApp()
	ps := newPropsSlot("old")
	ps.src.ownerApp = app
	v0 := ps.src.version
	vrc := &verifyReadContext{
		app:            app,
		propsOverrides: map[any]any{ps: "new"},
	}
	if got := ps.depPeekVersionReadOnly(vrc); got != v0+1 {
		t.Fatalf("depPeekVersionReadOnly with differing override = %d, want %d", got, v0+1)
	}
	if got := ps.Get(vrc); got != "new" {
		t.Fatalf("propsSlot.Get(vrc) = %q, want %q", got, "new")
	}
	if ps.value != "old" {
		t.Fatalf("propsSlot.value mutated by verify read: %q", ps.value)
	}
}

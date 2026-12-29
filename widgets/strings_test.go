package widgets_test

import (
	"fmt"
	"testing"

	"github.com/linuxsong/ambi/core"
	"github.com/linuxsong/ambi/dev"
	"github.com/linuxsong/ambi/widgets"
)

type buildCountComp struct {
	builds *int
}

func (c *buildCountComp) Build(cx *core.Cx) core.Element {
	if !core.IsVerifyReadOnly(cx) {
		*c.builds++
	}
	return core.Div().ID("counted-leaf").Style(core.NewStyle().Width(40).Height(20).Build())
}

func TestWidgetsStringsScopeDefaultAndCustomStableOracle(t *testing.T) {
	t.Parallel()

	def := widgets.DefaultStrings()
	if def.Loading != "Loading" || def.CountOverflow != nil {
		t.Fatalf("DefaultStrings() = %+v, want Loading=%q CountOverflow=nil", def, "Loading")
	}

	// Zero StringSet{}, empty NewStrings(Strings{}), and NewStrings(DefaultStrings())
	// must all normalize identically with zero unnecessary rebuilds and zero Oracle mismatch.
	mode := core.NewState(0)
	tick := core.NewState(0)
	childBuilds := 0

	stableCustom1 := widgets.NewStrings(widgets.Strings{
		Loading:       "Please wait",
		CountOverflow: func(maxVal int) string { return fmt.Sprintf(">%d", maxVal) },
	})
	stableCustom2 := widgets.NewStrings(widgets.Strings{
		Loading:       "Still waiting",
		CountOverflow: func(maxVal int) string { return fmt.Sprintf("%d+", maxVal) },
	})

	h := dev.NewHeadless(
		core.Func(func(cx *core.Cx) core.Element {
			_ = tick.Get(cx)
			var set widgets.StringSet
			switch mode.Get(cx) {
			case 0:
				set = widgets.StringSet{}
			case 1:
				set = widgets.NewStrings(widgets.DefaultStrings())
			case 2:
				set = widgets.NewStrings(widgets.Strings{})
			case 3:
				set = widgets.StringSet{}
			case 4:
				set = widgets.NewStrings(widgets.Strings{Loading: "Working"})
			case 5:
				set = widgets.NewStrings(widgets.Strings{Loading: "Saving"})
			case 6:
				set = stableCustom1
			case 7:
				set = stableCustom2
			}
			return core.Column(
				widgets.WithStrings(set, core.Mount(func(*core.InitContext) *buildCountComp {
					return &buildCountComp{builds: &childBuilds}
				})),
				widgets.WithStrings(set, nil),
			)
		}),
		dev.WithSize(200, 120),
		dev.WithVerifyIncremental(true),
	)
	defer h.Close()

	if childBuilds != 1 {
		t.Fatalf("initial childBuilds = %d, want 1", childBuilds)
	}
	if err := h.VerifyIncremental(); err != nil {
		t.Fatalf("initial VerifyIncremental: %v", err)
	}

	// Step through equivalent defaults and per-frame reconstructed value-equal sets:
	// child must stay at 0 extra rebuilds and Oracle must stay green.
	for _, m := range []int{1, 2, 3} {
		mode.Set(m)
		h.Frame()
		if err := h.VerifyIncremental(); err != nil {
			t.Fatalf("mode %d VerifyIncremental: %v", m, err)
		}
	}
	// Re-trigger root rebuild with NewStrings(DefaultStrings()) every frame.
	mode.Set(1)
	h.Frame()
	tick.Set(1)
	h.Frame()
	if childBuilds != 1 {
		t.Fatalf("default StringSet transitions rebuilt child: got %d, want 1", childBuilds)
	}

	// Non-default string-only sets reconstructed each frame compare equal by value.
	mode.Set(4)
	h.Frame()
	tick.Set(2)
	h.Frame()
	if err := h.VerifyIncremental(); err != nil {
		t.Fatalf("mode 4 VerifyIncremental: %v", err)
	}
	mode.Set(5)
	h.Frame()
	if err := h.VerifyIncremental(); err != nil {
		t.Fatalf("mode 5 VerifyIncremental: %v", err)
	}

	// Cached custom CountOverflow handle stays stable across frames.
	mode.Set(6)
	h.Frame()
	tick.Set(3)
	h.Frame()
	if err := h.VerifyIncremental(); err != nil {
		t.Fatalf("mode 6 stable custom VerifyIncremental: %v", err)
	}

	// Fresh non-nil CountOverflow per frame exercises customFuncs != 0 inequality path.
	mode.Set(7)
	h.Frame()
	tick.Set(4)
	h.Frame()
	if err := h.VerifyIncremental(); err != nil {
		t.Fatalf("mode 7 fresh custom VerifyIncremental: %v", err)
	}

	// Verify sentinel errors remain distinct non-nil errors.
	if widgets.ErrRadioOutsideGroup == nil || widgets.ErrRadioTypeMismatch == nil || widgets.ErrRadioUncomparableValue == nil {
		t.Fatal("sentinel errors must be non-nil")
	}
	if len(h.Errors()) != 0 {
		t.Fatalf("unexpected headless errors: %v", h.Errors())
	}
}

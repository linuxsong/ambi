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
	return core.Column(
		widgets.Button("").ID("str-btn").Content(core.Text("Go")).Loading(true).Element(),
		widgets.BadgeCount(120).ID("str-badge").Max(99).Element(),
	)
}

func TestWidgetsStringsScopeDefaultAndCustomStableOracle(t *testing.T) {
	t.Parallel()

	def := widgets.DefaultStrings()
	if def.Loading != "Loading" || def.CountOverflow != nil {
		t.Fatalf("DefaultStrings() = %+v, want Loading=%q CountOverflow=nil", def, "Loading")
	}

	// Zero StringSet{}, empty NewStrings(Strings{}), and NewStrings(DefaultStrings())
	// must all normalize identically with zero unnecessary rebuilds and zero Oracle mismatch,
	// while real Button/BadgeCount consumers react immediately when StringSet changes.
	mode := core.NewState(0)
	tick := core.NewState(0)
	childBuilds := 0

	stableCustom1 := widgets.NewStrings(widgets.Strings{
		Loading:       "Please wait",
		CountOverflow: func(limit int) string { return fmt.Sprintf(">%d", limit) },
	})
	stableCustom2 := widgets.NewStrings(widgets.Strings{
		Loading:       "Still waiting",
		CountOverflow: func(limit int) string { return fmt.Sprintf("%d++", limit) },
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
		dev.WithSize(200, 140),
		dev.WithManualClock(),
		dev.WithVerifyIncremental(true),
	)
	defer h.Close()

	assertConsumerStrings := func(stage, wantBtn, wantBadge string) {
		t.Helper()
		st := h.SemanticTree()
		btnSem, ok := st.Find("str-btn")
		if !ok || btnSem.Label() != wantBtn {
			t.Fatalf("%s str-btn label = %q (ok=%v), want %q", stage, btnSem.Label(), ok, wantBtn)
		}
		badgeSem, ok := st.Find("str-badge")
		if !ok || badgeSem.Label() != wantBadge {
			t.Fatalf("%s str-badge label = %q (ok=%v), want %q", stage, badgeSem.Label(), ok, wantBadge)
		}
	}

	if childBuilds != 1 {
		t.Fatalf("initial childBuilds = %d, want 1", childBuilds)
	}
	assertConsumerStrings("mode 0", "Loading", "99+")
	if err := h.VerifyIncremental(); err != nil {
		t.Fatalf("initial VerifyIncremental: %v", err)
	}

	// Step through equivalent defaults and per-frame reconstructed value-equal sets:
	// child must stay at 0 extra rebuilds and Oracle must stay green.
	for _, m := range []int{1, 2, 3} {
		mode.Set(m)
		h.Frame()
		assertConsumerStrings(fmt.Sprintf("mode %d", m), "Loading", "99+")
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

	// Non-default string-only sets reconstructed each frame compare equal by value and update consumers.
	mode.Set(4)
	h.Frame()
	assertConsumerStrings("mode 4", "Working", "99+")
	tick.Set(2)
	h.Frame()
	if err := h.VerifyIncremental(); err != nil {
		t.Fatalf("mode 4 VerifyIncremental: %v", err)
	}
	mode.Set(5)
	h.Frame()
	assertConsumerStrings("mode 5", "Saving", "99+")
	if err := h.VerifyIncremental(); err != nil {
		t.Fatalf("mode 5 VerifyIncremental: %v", err)
	}

	// Cached custom CountOverflow handle updates consumers and stays stable across frames.
	mode.Set(6)
	h.Frame()
	assertConsumerStrings("mode 6", "Please wait", ">99")
	tick.Set(3)
	h.Frame()
	if err := h.VerifyIncremental(); err != nil {
		t.Fatalf("mode 6 stable custom VerifyIncremental: %v", err)
	}

	// Switching to a second cached custom handle exercises customFuncs != 0 inequality path.
	mode.Set(7)
	h.Frame()
	assertConsumerStrings("mode 7", "Still waiting", "99++")
	tick.Set(4)
	h.Frame()
	if err := h.VerifyIncremental(); err != nil {
		t.Fatalf("mode 7 custom VerifyIncremental: %v", err)
	}

	// Direct consumer rebuild-stability proof: with Oracle disabled so CountOverflow is invoked
	// strictly by real consumer frames, reusing a cached StringSet yields +0 consumer invocations
	// across root ticks, whereas reconstructing a fresh closure each frame triggers consumer updates.
	cachedCalls := 0
	cachedSet := widgets.NewStrings(widgets.Strings{
		CountOverflow: func(limit int) string {
			cachedCalls++
			return fmt.Sprintf(">%d", limit)
		},
	})
	freshCalls := 0
	useFresh := core.NewState(false)
	tick2 := core.NewState(0)
	hStable := dev.NewHeadless(
		core.Func(func(cx *core.Cx) core.Element {
			_ = tick2.Get(cx)
			set := cachedSet
			if useFresh.Get(cx) {
				set = widgets.NewStrings(widgets.Strings{
					CountOverflow: func(limit int) string {
						freshCalls++
						return fmt.Sprintf("fresh>%d", limit)
					},
				})
			}
			return widgets.WithStrings(set, core.Mount(func(*core.InitContext) *buildCountComp {
				return &buildCountComp{builds: new(int)}
			}))
		}),
		dev.WithSize(200, 120),
		dev.WithManualClock(),
		dev.WithVerifyIncremental(false),
	)
	defer hStable.Close()

	if cachedCalls != 1 {
		t.Fatalf("initial cached CountOverflow calls = %d, want 1", cachedCalls)
	}
	tick2.Set(1)
	hStable.Frame()
	tick2.Set(2)
	hStable.Frame()
	if cachedCalls != 1 {
		t.Fatalf("reusing cached StringSet rebuilt BadgeCount consumer: calls=%d, want 1", cachedCalls)
	}
	useFresh.Set(true)
	hStable.Frame()
	tick2.Set(3)
	hStable.Frame()
	if freshCalls != 2 {
		t.Fatalf("fresh per-frame CountOverflow calls = %d, want 2 (inequality path control)", freshCalls)
	}

	// Verify sentinel errors remain distinct non-nil errors.
	if widgets.ErrRadioOutsideGroup == nil || widgets.ErrRadioTypeMismatch == nil || widgets.ErrRadioUncomparableValue == nil {
		t.Fatal("sentinel errors must be non-nil")
	}
	if len(h.Errors()) != 0 {
		t.Fatalf("unexpected headless errors: %v", h.Errors())
	}
}

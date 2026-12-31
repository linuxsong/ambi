package calendar_test

import (
	"testing"

	"github.com/linuxsong/ambi/calendar"
	"github.com/linuxsong/ambi/core"
	"github.com/linuxsong/ambi/dev"
)

type stringsChildComp struct {
	builds *int
}

func (c *stringsChildComp) Build(cx *core.Cx) core.Element {
	if !core.IsVerifyReadOnly(cx) {
		*c.builds++
	}
	return calendar.TimeField(calendar.TimeOfDay{}).
		ID("tf").
		HourCycle(core.HourCycle24).
		Element()
}

func TestCalendarStringsScopeAndOracle(t *testing.T) {
	t.Parallel()

	def := calendar.DefaultStrings()
	if def.Calendar != "Calendar" ||
		def.CalendarYears != "Years" ||
		def.CalendarUnavailable != "Unavailable" ||
		def.ChooseDate != "Choose date" ||
		def.EmptyDate != "Empty" ||
		def.DateRangePlaceholder != "Start date – End date" ||
		def.Clear != "Clear" ||
		def.Now != "Now" ||
		def.Done != "Done" {
		t.Fatalf("unexpected DefaultStrings: %+v", def)
	}

	mode := core.NewState(0)
	tick := core.NewState(0)
	builds := 0
	h := dev.NewHeadless(
		core.Func(func(cx *core.Cx) core.Element {
			_ = tick.Get(cx)
			var set calendar.StringSet
			switch mode.Get(cx) {
			case 0:
				set = calendar.StringSet{}
			case 1:
				set = calendar.NewStrings(calendar.DefaultStrings())
			case 2:
				set = calendar.NewStrings(calendar.Strings{})
			case 3:
				set = calendar.NewStrings(calendar.Strings{EmptyDate: "Unset"})
			case 4:
				set = calendar.NewStrings(calendar.Strings{EmptyDate: "None"})
			}
			return core.Column(
				calendar.WithStrings(set, core.Mount(func(*core.InitContext) *stringsChildComp {
					return &stringsChildComp{builds: &builds}
				})),
				calendar.WithStrings(set, nil),
			)
		}),
		dev.WithSize(240, 120),
		dev.WithManualClock(),
		dev.WithVerifyIncremental(true),
	)
	defer h.Close()

	assertEmptyText := func(want string) {
		t.Helper()
		h.Settle()
		seg, ok := h.Find("tf/hour")
		if !ok || seg.ValueText() != want {
			t.Fatalf("tf/hour ValueText = %q (ok=%v), want %q", seg.ValueText(), ok, want)
		}
	}

	assertEmptyText("Empty")
	if err := h.VerifyIncremental(); err != nil {
		t.Fatalf("initial VerifyIncremental: %v", err)
	}
	baseBuilds := builds

	// Equivalent zero / default / empty sets must not trigger rebuilds.
	for _, m := range []int{1, 2} {
		mode.Set(m)
		h.Frame()
		assertEmptyText("Empty")
		if err := h.VerifyIncremental(); err != nil {
			t.Fatalf("mode %d VerifyIncremental: %v", m, err)
		}
	}
	tick.Set(1)
	h.Frame()
	if builds != baseBuilds {
		t.Fatalf("default StringSet rebuilt child: got %d, want %d", builds, baseBuilds)
	}

	// Custom EmptyDate updates descendant TimeField immediately.
	mode.Set(3)
	h.Frame()
	assertEmptyText("Unset")
	if err := h.VerifyIncremental(); err != nil {
		t.Fatalf("mode 3 VerifyIncremental: %v", err)
	}
	mode.Set(4)
	h.Frame()
	assertEmptyText("None")
	if err := h.VerifyIncremental(); err != nil {
		t.Fatalf("mode 4 VerifyIncremental: %v", err)
	}
}

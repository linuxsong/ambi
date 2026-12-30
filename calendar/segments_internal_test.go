package calendar

import (
	"testing"

	"github.com/linuxsong/ambi/calendar/internal/dateformat"
	"github.com/linuxsong/ambi/core"
	"github.com/linuxsong/ambi/internal/cldr"
)

func TestSegmentEngineEraseBelowLowerBoundDoesNotWriteDraft(t *testing.T) {
	t.Parallel()

	adapter := segmentAdapter{
		fromISO: func(string, bool) segmentDraft { return segmentDraft{} },
		partBounds: func(cldr.DateField, bool) (lo, hi, digits int) {
			return 1, 12, 2
		},
		convertMode: func(state segmentFieldState, nextTwelve bool) segmentFieldState {
			state.twelve = nextTwelve
			return state
		},
		evaluate: func(_ *core.Cx, state segmentFieldState, _, _ int, _ bool) segmentFieldState {
			return state
		},
		canEdit: func() bool { return true },
	}
	cfg := segmentConfig{
		dates:  cldr.DateLocale("en-US"),
		tokens: dateformat.ParseSegmentPattern("hh:mm"),
		twelve: true,
	}
	eng := newSegmentEngine(adapter, cfg)
	eng.save(segmentFieldState{
		typing: true,
		edit:   cldr.Hour,
		typed:  "00",
		twelve: true,
	})

	eng.erase(nil, cfg, cldr.Hour, false)
	got := eng.state.Peek()
	if got.draft[cldr.Hour].set {
		t.Fatalf("erase leaving '0' below lo=1 wrote draft=%+v, want unset", got.draft[cldr.Hour])
	}
	if !got.typing || got.edit != cldr.Hour || got.typed != "0" {
		t.Fatalf("erase leaving '0' state = {typing:%v edit:%v typed:%q}, want {true hour 0}", got.typing, got.edit, got.typed)
	}
}

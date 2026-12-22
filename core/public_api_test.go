package core_test

import (
	"testing"

	"github.com/linuxsong/ambi/core"
)

type sampleComponent struct {
	count *core.State[int]
}

func (s *sampleComponent) Build(cx *core.Cx) core.Element {
	_ = s.count.Get(cx)
	return core.Func(func(*core.Cx) core.Element { return nil })
}

func TestPublicAPIContracts(t *testing.T) {
	t.Parallel()
	var _ core.ReadContext = (*core.Cx)(nil)
	var _ core.EnvironmentContext = (*core.Cx)(nil)
	var _ core.FrameClock = (*core.Cx)(nil)
	var _ core.Scope = (*core.Cx)(nil)
	var _ core.Scope = (*core.InitContext)(nil)
	var _ core.ReadSource[int] = (*core.State[int])(nil)
	var _ core.ReadSource[int] = (*core.CustomState[int])(nil)
	var _ core.ReadSource[int] = (*core.Computed[int])(nil)
	var _ core.ListSource[string] = (*core.List[string])(nil)
	var _ core.Element = core.Mount(func(*core.InitContext) *sampleComponent {
		return &sampleComponent{count: core.NewState(0)}
	})

	// Ensure InitContext does NOT implement ReadContext or EnvironmentContext.
	var ic any = (*core.InitContext)(nil)
	if _, ok := ic.(core.ReadContext); ok {
		t.Fatalf("InitContext must not implement ReadContext")
	}
	if _, ok := ic.(core.EnvironmentContext); ok {
		t.Fatalf("InitContext must not implement EnvironmentContext")
	}

	// Ensure Computed callback argument does NOT implement EnvironmentContext or FrameClock.
	s := core.NewState(1)
	comp := core.NewComputed(func(rc core.ReadContext) int {
		if _, ok := rc.(core.EnvironmentContext); ok {
			t.Fatalf("Computed ReadContext must not implement EnvironmentContext")
		}
		if _, ok := rc.(core.FrameClock); ok {
			t.Fatalf("Computed ReadContext must not implement FrameClock")
		}
		return s.Get(rc) + 1
	})
	if got := comp.Peek(); got != 2 {
		t.Fatalf("comp.Peek() = %d, want 2", got)
	}

	// Lock D4481 exported signatures: IsVerifyReadOnly and ReadTracker.Replace.
	checkD4481 := func(
		isRO func(core.ReadContext) bool,
		replace func(*core.ReadTracker, core.ReadContext, func(core.ReadContext)),
	) {
		if isRO(nil) {
			t.Fatalf("IsVerifyReadOnly(nil) must be false")
		}
		if isRO((*core.Cx)(nil)) {
			t.Fatalf("IsVerifyReadOnly((*Cx)(nil)) must be false")
		}
		_ = replace
	}
	checkD4481(core.IsVerifyReadOnly, (*core.ReadTracker).Replace)
	// Ensure ReadTracker public API works cleanly.
	tr := core.NewReadTracker()
	tr.Track(nil, func(rc core.ReadContext) {
		_ = s.Get(rc)
	})
	v0 := tr.Version(nil)
	s.Set(2)
	if tr.Version(nil) <= v0 {
		t.Fatalf("ReadTracker version should advance")
	}
	v1 := tr.Version(nil)
	s.Set(3)
	tr.Replace(nil, nil)
	if tr.Version(nil) <= v1 {
		t.Fatalf("ReadTracker.Replace(nil, nil) must advance version when old dep changed")
	}
	v2 := tr.Version(nil)
	tr.Track(nil, func(rc core.ReadContext) {
		_ = s.Get(rc)
	})
	tr.Reset()
	if tr.Version(nil) != v2 {
		t.Fatalf("ReadTracker Reset must preserve monotonic version silently")
	}

	// Ensure public geometry and path APIs work.
	r := core.Rect{X: 0, Y: 0, Width: 20, Height: 10}.Inset(2)
	if r.Center() != (core.Point{X: 10, Y: 5}) {
		t.Fatalf("unexpected Rect center: %+v", r.Center())
	}
	if got := core.JoinPath("a/b", "c%d"); got != "a%2Fb/c%25d" {
		t.Fatalf("JoinPath = %q", got)
	}
	if got := core.EscapePathSegment("plain"); got != "plain" {
		t.Fatalf("EscapePathSegment = %q", got)
	}
	_ = core.NewRef()
	_ = core.NewGlobalKey()
}

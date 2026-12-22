package core

import "testing"

func BenchmarkStateSet(b *testing.B) {
	s := NewState(0)
	b.ReportAllocs()
	for i := range b.N {
		s.Set(i)
	}
}

func BenchmarkComputedGet(b *testing.B) {
	app := newApp()
	s := NewState(42)
	c := NewComputed(func(rc ReadContext) int { return s.Get(rc) * 2 })
	var rec readRecorder
	subCx := &Cx{app: app, readTarget: &rec}
	_ = c.Get(subCx)
	noop := &testSub{}
	for _, r := range rec.reads {
		r.dep.depSubscribe(noop)
	}
	readCx := newCx(app)
	var sink int
	b.ReportAllocs()
	for b.Loop() {
		sink = c.Get(readCx)
	}
	_ = sink
}

func BenchmarkSelectorIs(b *testing.B) {
	app := newApp()
	s := NewState(42)
	sel := NewSelector(func(rc ReadContext) int { return s.Get(rc) })
	var rec readRecorder
	subCx := &Cx{app: app, readTarget: &rec}
	_ = sel.Is(subCx, 42)
	noop := &testSub{}
	for _, r := range rec.reads {
		r.dep.depSubscribe(noop)
	}
	readCx := newCx(app)
	var sink bool
	b.ReportAllocs()
	for b.Loop() {
		sink = sel.Is(readCx, 42)
	}
	_ = sink
}

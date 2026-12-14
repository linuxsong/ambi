package ui

import "testing"

// Count validation visits separately from computes. A clean, unbound graph
// may do exponential work even if it never calls compute again.
type derivedVisitProbe struct {
	modelKeyEdge
	pulls, checks int
}

func (p *derivedVisitProbe) pullModelKey(*valueDomain) { p.pulls++ }
func (p *derivedVisitProbe) modelParent() *derivedNode { p.checks++; return nil }
func (p *derivedVisitProbe) verifyModelInputs()        { p.checks++ }

func TestDerivedDeepDiamondLinear(t *testing.T) {
	const depth = 30
	var input Value[int]
	var probe derivedVisitProbe
	var dep any = &probe
	var calls, checks int
	leaf := Derive(func(at ReadContext) int {
		if dmVerifyEval(at) {
			checks++
		} else {
			calls++
			at.(*derivedClock).read(&input.source, &dep)
		}
		return input.Get(at)
	})
	top := leaf
	for range depth {
		previous := top
		branch := func(at ReadContext) int {
			if dmVerifyEval(at) {
				checks++
			} else {
				calls++
			}
			return previous.Get(at) + previous.Get(at)
		}
		left, right := Derive(branch), Derive(branch)
		top = Derive(func(at ReadContext) int {
			if dmVerifyEval(at) {
				checks++
			} else {
				calls++
			}
			return (left.Get(at) + right.Get(at)) / 4
		})
	}
	const nodes = 1 + 3*depth
	w := &windowRuntime{app: &App{}}
	event := &Cx{w: w}
	if got := top.Get(event); got != 0 || calls != nodes || probe.pulls > 1 {
		t.Fatalf("initial read = %d, computes = %d, leaf validations = %d", got, calls, probe.pulls)
	}
	probe.pulls = 0
	top.Get(event)
	if calls != nodes || probe.pulls != 1 || input.source.app.Load() != nil {
		t.Fatalf("unbound cache: computes = %d, leaf validations = %d, owner = %p", calls, probe.pulls, input.source.app.Load())
	}
	input.Set(3)
	w.verifyNotify = true
	if got := top.Get(event); got != 3 || calls != 2*nodes || checks != nodes {
		t.Fatalf("changed read = %d, computes = %d, read-only checks = %d", got, calls, checks)
	}
	w.verifyNotify = false
	checks = 0
	if got := top.readOnly(w.app.values, nil, w); got != 3 || checks != nodes {
		t.Fatalf("read-only result = %d, visits = %d", got, checks)
	}
	// Use the real Value edge for binding and subscription.
	leaf.node.reader.reads[0].dep = nil
	tracked := &Cx{w: w, valuePhase: valueRender}
	top.Get(tracked)
	w.commitValueReads()
	defer w.closeValues()
	if input.source.app.Load() != w.app.values || !input.source.hasReaders() {
		t.Fatal("first tracked read did not bind and subscribe the whole graph")
	}
	leaf.node.reader.reads[0].dep = &dep
	top.node.verifyInputs()
	leaf.node.reader.reads[0].dep = nil
	if probe.checks != 1 {
		t.Fatalf("verified one leaf %d times", probe.checks)
	}
}

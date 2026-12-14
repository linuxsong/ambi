package ui

import (
	"fmt"
	"math"
	"strings"
	"testing"
)

func TestDerivedIncrementalVerificationChecksCleanDependencies(t *testing.T) {
	var source Value[int]
	// Change only the dependency version. A complete rebuild would still
	// produce identical UI, so it cannot detect the missed mark by itself.
	d := Derive(func(at ReadContext) int { return source.Get(at) % 10 })
	child := newView(func(cx *Cx) Element { return Text(fmt.Sprint(d.Get(cx))) })
	h := NewHeadless(newView(func(*Cx) Element { return Div().Child(Embed(child)) }),
		HeadlessOptions{verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)
	before := h.w.presented
	h.Run(func(*App) {
		source.value = 10
		source.source.version++
		h.w.markDirty()
	})
	if len(h.Errors()) == 0 || h.w.presented != before {
		t.Fatalf("a clean derived value escaped verification with an obsolete dependency: %v", h.Errors())
	}
}

func TestDerivedIncrementalVerificationChecksPureResultBits(t *testing.T) {
	d := Derive(func(ReadContext) float32 { return math.Float32frombits(0x7f800001) })
	child := newView(func(cx *Cx) Element {
		return Text(fmt.Sprint(math.IsNaN(float64(d.Get(cx)))))
	})
	h := NewHeadless(newView(func(*Cx) Element { return Div().Child(Embed(child)) }),
		HeadlessOptions{verifyIncremental: true})
	defer h.Close()
	h.Run(func(*App) { h.w.markDirty() })
	noErrors(t, h) // the unchanged signaling NaN must not become a quiet NaN
	before := h.w.presented
	h.Run(func(*App) {
		// Simulate a missed version bump and push after changing only the
		// cached NaN's quiet bit. The formatted window output is identical.
		d.value = math.Float32frombits(0x7fc00001)
		h.w.markDirty()
	})
	if len(h.Errors()) == 0 || h.w.presented != before {
		t.Fatalf("a mutation to the cached result's bits escaped verification: %v", h.Errors())
	}
}

func TestDerivedNotifyVerificationDetectsImpureCompute(t *testing.T) {
	t.Setenv("AMBI_VERIFY_INCREMENTAL", "")
	computes := 0
	d := Derive(func(ReadContext) int {
		computes++
		return computes
	})
	h := NewHeadless(newView(func(cx *Cx) Element { return Text(fmt.Sprint(d.Get(cx))).ID("result") }),
		HeadlessOptions{verifyNotify: true})
	defer h.Close()
	var reported bool
	for _, err := range h.Errors() {
		msg := strings.ToLower(err.Error())
		if strings.Contains(msg, "derived") && strings.Contains(msg, "idempotent") {
			reported = true
		}
	}
	if !reported {
		t.Fatalf("the diagnostic did not identify the impure derived compute: %v", h.Errors())
	}
	var read int
	h.Run(func(*App) { read = d.Get(&Cx{w: h.w}) })
	assertDerivedText(t, h.w, "result", fmt.Sprint(read))
}

func TestDerivedNotifyVerificationChecksReusedValuesWithoutChangingCache(t *testing.T) {
	t.Setenv("AMBI_VERIFY_INCREMENTAL", "")
	var left, right, pulse Value[int]
	left.Set(4)
	right.Set(9)
	useRight := false // intentionally untracked
	d := Derive(func(at ReadContext) int {
		if useRight {
			return right.Get(at)
		}
		return left.Get(at)
	})
	child := newView(func(cx *Cx) Element { return Text(fmt.Sprint(d.Get(cx))).ID("result") })
	sibling := newView(func(cx *Cx) Element { return Text(fmt.Sprint(pulse.Get(cx))) })
	h := NewHeadless(newView(func(*Cx) Element { return Div().Child(Embed(child), Embed(sibling)) }),
		HeadlessOptions{verifyNotify: true})
	defer h.Close()
	noErrors(t, h)
	assertDerivedText(t, h.w, "result", "4")
	h.Run(func(*App) {
		useRight = true
		pulse.Set(1)
	})
	var reported bool
	for _, err := range h.Errors() {
		if strings.Contains(strings.ToLower(err.Error()), "derived") {
			reported = true
		}
	}
	if !reported {
		t.Fatalf("the diagnostic did not identify the stale derived value: %v", h.Errors())
	}
	assertDerivedText(t, h.w, "result", "4")
	var read int
	h.Run(func(*App) { read = d.Get(&Cx{w: h.w}) })
	if read != 4 || valueSubscriberCount(&left.source) != 1 || valueSubscriberCount(&right.source) != 0 {
		t.Fatalf("the diagnostic mutated the cache or dependency edges: read %d, left %d, right %d",
			read, valueSubscriberCount(&left.source), valueSubscriberCount(&right.source))
	}
}

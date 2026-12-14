package ui

import (
	"fmt"
	"math"
	"runtime"
	"strings"
	"testing"
	"weak"
)

func assertDerivedText(t *testing.T, w *windowRuntime, id, want string) {
	t.Helper()
	if w.presented != nil {
		if n := w.presented.byID.get(id); n != nil {
			if n.text != want {
				t.Fatalf("%s displays %q, want %q", id, n.text, want)
			}
			return
		}
	}
	t.Fatalf("%s missing from the presented frame", id)
}

// Both diagnostics deliberately run extra callbacks. Tests of the number of
// production computations use the ordinary frame pipeline.
func countDerivedComputations(t *testing.T) {
	t.Helper()
	t.Setenv("AMBI_VERIFY_NOTIFY", "")
	t.Setenv("AMBI_VERIFY_INCREMENTAL", "")
}

func TestDerivedSwitchesDependencies(t *testing.T) {
	countDerivedComputations(t)
	var choose Value[bool]
	var left, right Value[int]
	left.Set(3)
	right.Set(7)
	computes := 0
	d := Derive(func(at ReadContext) int {
		computes++
		if choose.Get(at) {
			return right.Get(at)
		}
		return left.Get(at)
	})
	h := headless(t, newView(func(cx *Cx) Element { return Text(fmt.Sprint(d.Get(cx))).ID("result") }))
	assertDerivedText(t, h.w, "result", "3")
	h.Run(func(*App) { choose.Set(true) })
	assertDerivedText(t, h.w, "result", "7")
	if valueSubscriberCount(&left.source) != 0 || valueSubscriberCount(&right.source) != 1 {
		t.Fatal("the successful computation did not replace its dependency")
	}
	before, calls := h.w.presented, computes
	h.Run(func(*App) { left.Set(11) })
	if h.w.presented != before || computes != calls {
		t.Fatal("an old dependency scheduled a frame or recomputed the derived value")
	}
	h.Run(func(*App) { right.Set(19) })
	assertDerivedText(t, h.w, "result", "19")
	noErrors(t, h)
}

func TestDerivedEquality(t *testing.T) {
	t.Run("pure value", func(t *testing.T) {
		var source Value[int]
		type sample struct{ counts [2]int }
		d := Derive(func(at ReadContext) sample {
			return sample{[2]int{source.Get(at) / 10, 1}}
		})
		h := headless(t, newView(func(cx *Cx) Element {
			return Text(fmt.Sprint(d.Get(cx).counts[0])).ID("result")
		}))
		before, gen := h.w.presented, h.w.gen
		h.Run(func(*App) { source.Set(5) })
		if h.w.presented != before || h.w.gen != gen {
			t.Fatal("equal pure value scheduled a frame")
		}
		h.Run(func(*App) { source.Set(12) })
		assertDerivedText(t, h.w, "result", "1")
		noErrors(t, h)
	})
	t.Run("explicit equality", func(t *testing.T) {
		var source Value[int]
		d := DeriveFunc(func(at ReadContext) []int { return []int{source.Get(at) / 10} },
			func(a, b []int) bool { return a[0] == b[0] })
		h := headless(t, newView(func(cx *Cx) Element {
			return Text(fmt.Sprint(d.Get(cx)[0])).ID("result")
		}))
		before := h.w.presented
		h.Run(func(*App) { source.Set(5) })
		if h.w.presented != before {
			t.Fatal("DeriveFunc ignored its equality function")
		}
		h.Run(func(*App) { source.Set(12) })
		assertDerivedText(t, h.w, "result", "1")
		noErrors(t, h)
	})
	t.Run("non-pure value", func(t *testing.T) {
		var source Value[int]
		record := new(int)
		d := Derive(func(at ReadContext) *int { source.Get(at); return record })
		h := headless(t, newView(func(cx *Cx) Element { return Text(fmt.Sprint(*d.Get(cx))) }))
		before := h.w.presented
		h.Run(func(*App) { source.Set(1) })
		if h.w.presented == before {
			t.Fatal("an unchanged pointer was incorrectly cut off")
		}
		noErrors(t, h)
	})
	t.Run("NaN", func(t *testing.T) {
		var source Value[int]
		d := Derive(func(at ReadContext) float64 { source.Get(at); return math.NaN() })
		h := headless(t, newView(func(cx *Cx) Element { return Text(fmt.Sprint(d.Get(cx))) }))
		for i := 1; i <= 2; i++ {
			before := h.w.presented
			h.Run(func(*App) { source.Set(i) })
			if h.w.presented == before {
				t.Fatal("NaN was incorrectly cut off")
			}
		}
		noErrors(t, h)
	})
}

func TestDerivedDiamondStabilizesOnce(t *testing.T) {
	countDerivedComputations(t)
	var input Value[int]
	var calls [4]int
	a := Derive(func(at ReadContext) int { calls[0]++; return input.Get(at) })
	left := Derive(func(at ReadContext) int { calls[1]++; return a.Get(at) * 2 })
	right := Derive(func(at ReadContext) int { calls[2]++; return a.Get(at) * 3 })
	sum := Derive(func(at ReadContext) int {
		calls[3]++
		return left.Get(at) + right.Get(at)
	})
	var shown []int
	h := headless(t, newView(func(cx *Cx) Element {
		value := sum.Get(cx)
		shown = append(shown, value)
		return Text(fmt.Sprint(value))
	}))
	calls, shown = [4]int{}, nil
	var eager bool
	h.Run(func(*App) {
		input.Set(1)
		input.Set(2)
		input.Set(3)
		eager = calls != [4]int{}
	})
	if eager {
		t.Fatal("a write eagerly computed the diamond")
	}
	if calls != [4]int{1, 1, 1, 1} || len(shown) != 1 || shown[0] != 15 {
		t.Fatalf("computations %v, renders %v, want one computation per node and only 15", calls, shown)
	}
	noErrors(t, h)
}

func TestDerivedSharedCacheSurvivesFailedWindow(t *testing.T) {
	var input Value[int]
	d := Derive(func(at ReadContext) int { return input.Get(at) * 2 })
	fail := false
	h := headless(t, newView(func(cx *Cx) Element {
		v := d.Get(cx)
		if fail {
			return Div().Child(Text("a").ID("duplicate"), Text("b").ID("duplicate"))
		}
		return Text(fmt.Sprint(v)).ID("result")
	}))
	var second *windowRuntime
	h.Run(func(a *App) {
		second = a.openHeadless(WindowOptions{}, newView(func(cx *Cx) Element {
			return Text(fmt.Sprint(d.Get(cx))).ID("result")
		}))
	})
	before := h.w.presented
	h.Run(func(*App) {
		fail = true
		input.Set(2)
	})
	if len(h.Errors()) != 1 || h.w.presented != before {
		t.Fatalf("failed window unexpectedly presented: %v", h.Errors())
	}
	assertDerivedText(t, second, "result", "4")
	h.Run(func(*App) {
		fail = false
		h.w.markDirty()
	})
	assertDerivedText(t, h.w, "result", "4")
	if len(h.Errors()) != 1 {
		t.Fatalf("unexpected errors after retry: %v", h.Errors())
	}
}

func TestDerivedClosedWindowLiveHeap(t *testing.T) {
	var input Value[int]
	middle := Derive(func(at ReadContext) int { return input.Get(at) + 1 })
	d := Derive(func(at ReadContext) int { return middle.Get(at) + 1 })
	h := headless(t, newView(func(cx *Cx) Element { return Text(fmt.Sprint(d.Get(cx))) }))
	var closed weak.Pointer[windowRuntime]
	h.Run(func(a *App) {
		closed = weak.Make(a.openHeadless(WindowOptions{}, newView(func(cx *Cx) Element {
			return Text(fmt.Sprint(d.Get(cx)))
		})))
	})
	h.Run(func(*App) {
		input.Set(1) // Closing a reader must also work with stabilization pending.
		closed.Value().closeRuntime()
	})
	runtime.GC()
	if closed.Value() != nil {
		t.Fatal("the retained derived chain keeps the closed window alive")
	}
	noErrors(t, h)
	runtime.KeepAlive(d)
}

func TestDerivedWithoutReaders(t *testing.T) {
	countDerivedComputations(t)
	var input Value[int]
	var show Value[bool]
	show.Set(true)
	computes := 0
	middle := Derive(func(at ReadContext) int { return input.Get(at) + 1 })
	d := Derive(func(at ReadContext) int { computes++; return middle.Get(at) * 2 })
	h := headless(t, newView(func(cx *Cx) Element {
		if show.Get(cx) {
			return Text(fmt.Sprint(d.Get(cx))).ID("result")
		}
		return Div()
	}))
	h.Run(func(*App) { show.Set(false) })
	before, calls := h.w.presented, computes
	h.Run(func(*App) { input.Set(9) })
	if h.w.presented != before || computes != calls || valueSubscriberCount(&input.source) != 0 {
		t.Fatal("derived chain stayed subscribed after its last reader left")
	}
	var read, again int
	h.Run(func(*App) {
		at := &Cx{w: h.w}
		read, again = d.Get(at), d.Get(at)
	})
	if read != 20 || again != read || computes != calls+1 || h.w.presented != before ||
		valueSubscriberCount(&input.source) != 0 {
		t.Fatalf("untracked reads returned %d and %d after %d computations, want 20 twice and one computation",
			read, again, computes-calls)
	}
	noErrors(t, h)
}

func TestDerivedWithoutReadersCanBeCollected(t *testing.T) {
	var input Value[int]
	var show Value[bool]
	show.Set(true)
	d := Derive(func(at ReadContext) int { return input.Get(at) })
	ref := weak.Make(d)
	h := headless(t, newView(func(cx *Cx) Element {
		if show.Get(cx) {
			return Text(fmt.Sprint(d.Get(cx)))
		}
		return Div()
	}))
	h.Run(func(*App) {
		show.Set(false)
		d = nil
	})
	runtime.GC()
	if ref.Value() != nil || valueSubscriberCount(&input.source) != 0 {
		t.Fatal("a dependency or the application keeps a derived value with no readers alive")
	}
	noErrors(t, h)
	runtime.KeepAlive(&input)
}

func TestDerivedRereadKeepsDependencySubscription(t *testing.T) {
	var input Value[int]
	var showDirect Value[bool]
	var touch Value[int]
	showDirect.Set(true)
	direct := newView(func(cx *Cx) Element { return Text(fmt.Sprint(input.Get(cx))) })
	d := Derive(func(at ReadContext) int { return input.Get(at) })
	reader := newView(func(cx *Cx) Element {
		touch.Get(cx)
		return Text(fmt.Sprint(d.Get(cx))).ID("result")
	})
	h := headless(t, newView(func(cx *Cx) Element {
		p := Div()
		if showDirect.Get(cx) {
			p.Child(Embed(direct))
		}
		return p.Child(Embed(reader))
	}))
	h.Run(func(*App) { showDirect.Set(false) })
	// The direct reader occupied the inline slot. If rereading d ever
	// removes and reattaches its dependency, it takes that vacant slot.
	if input.source.first != nil || len(input.source.others) != 1 {
		t.Fatal("the direct reader did not leave a vacant inline slot")
	}
	dependency := input.source.others[0].reader
	h.Run(func(*App) { touch.Set(1) })
	if input.source.first != nil || len(input.source.others) != 1 || input.source.others[0].reader != dependency {
		t.Fatal("rereading a derived value replaced its dependency subscription")
	}
	h.Run(func(*App) { input.Set(6) })
	assertDerivedText(t, h.w, "result", "6")
	noErrors(t, h)
}

func TestDerivedRetainedReadMovesWhenAnotherReadUnsubscribes(t *testing.T) {
	countDerivedComputations(t)
	var input, stage Value[int]
	var removeTemporary Value[bool]
	a := Derive(func(at ReadContext) int { return input.Get(at) })
	b := Derive(func(at ReadContext) int { return a.Get(at) })
	pin := newView(func(cx *Cx) Element { return Text(fmt.Sprint(a.Get(cx))) })
	temporary := newView(func(cx *Cx) Element {
		if removeTemporary.Get(cx) {
			return Div()
		}
		return Text(fmt.Sprint(b.Get(cx)))
	})
	change := newView(func(cx *Cx) Element {
		switch stage.Get(cx) {
		case 0:
			return Text(fmt.Sprint(a.Get(cx), b.Get(cx)))
		case 1:
			return Text(fmt.Sprint(a.Get(cx)))
		default:
			return Div()
		}
	})
	h := headless(t, newView(func(*Cx) Element {
		return Div().Child(Embed(pin)).Child(Embed(temporary)).Child(Embed(change))
	}))
	h.Run(func(*App) { removeTemporary.Set(true) })
	if count := valueSubscriberCount(&a.node.source); count != 3 {
		t.Fatalf("first source has %d readers, want 3", count)
	}
	h.Run(func(*App) { stage.Set(1) }) // dropping b's last reader moves change's slot on a
	h.Run(func(*App) { stage.Set(2) }) // the retained reader must remove that new slot
	if count := valueSubscriberCount(&a.node.source); count != 1 {
		t.Fatalf("first source has %d readers, want only the pinned reader", count)
	}
	noErrors(t, h)
}

func TestDerivedFirstCalculationPanicInBuildCanRetry(t *testing.T) {
	var input Value[int]
	d := Derive(func(at ReadContext) int {
		n := input.Get(at)
		if n == 1 {
			panic("bad input in compute")
		}
		return n
	})
	h := headless(t, newView(func(cx *Cx) Element {
		if input.Get(cx) == 0 {
			return Text("initial").ID("result")
		}
		return Text(fmt.Sprint(d.Get(cx))).ID("result")
	}))
	before := h.w.presented
	h.Run(func(*App) { input.Set(1) })
	if errs := h.Errors(); len(errs) != 1 || !strings.Contains(errs[0].Error(), "bad input in compute") || h.w.presented != before {
		t.Fatalf("initial failing compute did not preserve the old frame: %v", errs)
	}
	h.Run(func(*App) { input.Set(2) })
	assertDerivedText(t, h.w, "result", "2")
	if len(h.Errors()) != 1 {
		t.Fatalf("unexpected errors after retry: %v", h.Errors())
	}
}

func TestDerivedStabilizationPanicKeepsOldAndNewDependencies(t *testing.T) {
	var choose Value[bool]
	var old, next Value[int]
	old.Set(3)
	d := Derive(func(at ReadContext) int {
		if !choose.Get(at) {
			return old.Get(at)
		}
		n := next.Get(at)
		if n == 0 {
			panic("new input must be positive")
		}
		return n
	})
	h := headless(t, newView(func(cx *Cx) Element { return Text(fmt.Sprint(d.Get(cx))).ID("result") }))
	before := h.w.presented
	h.Run(func(*App) { choose.Set(true) })
	if errs := h.Errors(); len(errs) != 1 || !strings.Contains(errs[0].Error(), "new input must be positive") || h.w.presented != before {
		t.Fatalf("stabilization failure did not surface at the reader with the old frame retained: %v", errs)
	}
	if valueSubscriberCount(&old.source) != 1 || valueSubscriberCount(&next.source) != 1 {
		t.Fatal("the failed compute did not keep both the old dependency and the newly-read one")
	}
	h.Run(func(*App) { old.Set(4) })
	if len(h.Errors()) != 2 || h.w.presented != before {
		t.Fatalf("writing the previous dependency did not retry the failed compute: %v", h.Errors())
	}
	h.Run(func(*App) { next.Set(9) })
	assertDerivedText(t, h.w, "result", "9")
	if len(h.Errors()) != 2 || valueSubscriberCount(&old.source) != 0 {
		t.Fatalf("successful retry retained the old dependency or reported another error: %v", h.Errors())
	}
}

func TestDerivedRepairAfterUpstreamPublished(t *testing.T) {
	countDerivedComputations(t)
	var input Value[int]
	var repaired Value[bool]
	upstream := Derive(func(at ReadContext) int { return input.Get(at) })
	downstream := Derive(func(at ReadContext) int {
		value := upstream.Get(at)
		ok := repaired.Get(at)
		if value > 0 && !ok {
			panic("downstream fails after the upstream publishes")
		}
		return value
	})
	h := headless(t, newView(func(cx *Cx) Element {
		return Text(fmt.Sprint(downstream.Get(cx))).ID("result")
	}))
	before := h.w.presented
	h.Run(func(*App) { input.Set(1) })
	if h.w.presented != before || len(h.Errors()) == 0 {
		t.Fatalf("the failed frame replaced its predecessor or did not report an error: %v", h.Errors())
	}
	h.Run(func(*App) { repaired.Set(true) })
	assertDerivedText(t, h.w, "result", "1")
}

func TestDerivedCutoffPreservesPaintOnlyFrame(t *testing.T) {
	var input, paint Value[int]
	d := Derive(func(at ReadContext) int { return input.Get(at) / 10 })
	h := headless(t, newView(func(cx *Cx) Element {
		return Div().Column().Child(Text(fmt.Sprint(d.Get(cx))).ID("result"), Canvas(func(p *Painter) {
			p.FillRect(0, 0, float32(paint.Get(p)+1), 2, RGB(0))
		}).Width(20).Height(20))
	}))
	before, gen, layouts := h.w.presented, h.w.gen, h.w.layouts
	h.Run(func(*App) { input.Set(1) })
	if h.w.presented != before || h.w.gen != gen || h.w.layouts != layouts {
		t.Fatal("equal derived value did not suppress the full frame")
	}
	h.Run(func(*App) {
		paint.Set(5)
		input.Set(2)
	})
	if h.w.presented == before || !h.w.presented.repainted || h.w.layouts != layouts {
		t.Fatal("equal derived value suppressed or promoted a concurrent repaint")
	}
	noErrors(t, h)
}

func assertDerivedPanic(t *testing.T, run func()) {
	t.Helper()
	var caught any
	func() {
		defer func() { caught = recover() }()
		run()
	}()
	if caught == nil {
		t.Fatal("operation did not panic")
	}
}

func TestDerivedRejectsInvalidUse(t *testing.T) {
	t.Run("nil equality", func(t *testing.T) {
		assertDerivedPanic(t, func() { DeriveFunc(func(ReadContext) int { return 0 }, nil) })
	})
	t.Run("zero value", func(t *testing.T) {
		var d Derived[int]
		assertDerivedPanic(t, func() { d.Get(nil) })
	})
	tests := map[string]func(*Cx) int{
		"write bound Value": func(cx *Cx) int {
			var input Value[int]
			return Derive(func(at ReadContext) int { n := input.Get(at); input.Set(n + 1); return n }).Get(cx)
		},
		"write unbound Value": func(cx *Cx) int {
			var unrelated Value[int]
			return Derive(func(ReadContext) int { unrelated.Set(1); return 0 }).Get(cx)
		},
		"read Value with captured context": func(cx *Cx) int {
			var input Value[int]
			return Derive(func(ReadContext) int { return input.Get(cx) }).Get(cx)
		},
		"read Derived with captured context": func(cx *Cx) int {
			inner := Derive(func(ReadContext) int { return 0 })
			return Derive(func(ReadContext) int { return inner.Get(cx) }).Get(cx)
		},
		"cycle": func(cx *Cx) int {
			var a *Derived[int]
			b := Derive(func(at ReadContext) int { return a.Get(at) })
			a = Derive(func(at ReadContext) int { return b.Get(at) })
			return a.Get(cx)
		},
		"frame time with captured context": func(cx *Cx) int {
			var anim Animated[float32]
			return Derive(func(ReadContext) int { return int(anim.Value(cx)) }).Get(cx)
		},
	}
	for name, read := range tests {
		t.Run(name, func(t *testing.T) {
			// Use an event-style, untracked context so this checks the
			// computation guard even outside a build or paint.
			h := headless(t, newView(func(*Cx) Element { return Div() }))
			var caught any
			h.Run(func(*App) {
				defer func() { caught = recover() }()
				read(&Cx{w: h.w})
			})
			if caught == nil {
				t.Fatal("invalid computation did not panic")
			}
			noErrors(t, h)
		})
	}
	t.Run("read Value with captured Painter", func(t *testing.T) {
		var input Value[int]
		h := headless(t, newView(func(*Cx) Element {
			return Canvas(func(p *Painter) {
				Derive(func(ReadContext) int { return input.Get(p) }).Get(p)
			}).Width(20).Height(20)
		}))
		if len(h.Errors()) != 1 {
			t.Fatalf("captured Painter did not report one frame error: %v", h.Errors())
		}
	})
}

func TestDerivedApplicationOwnership(t *testing.T) {
	var left, right Value[int]
	a := Derive(func(at ReadContext) int { return left.Get(at) })
	b := Derive(func(at ReadContext) int { return right.Get(at) })
	view := func(d *Derived[int]) View {
		return newView(func(cx *Cx) Element { return Text(fmt.Sprint(d.Get(cx))).ID("result") })
	}
	one, two := headless(t, view(a)), headless(t, view(b))
	done := make(chan struct{})
	go func() { one.Run(func(*App) { left.Set(5) }); close(done) }()
	two.Run(func(*App) { right.Set(9) })
	<-done
	assertDerivedText(t, one.w, "result", "5")
	assertDerivedText(t, two.w, "result", "9")
	noErrors(t, one)
	noErrors(t, two)
	foreign := headless(t, view(a))
	if errs := foreign.Errors(); len(errs) != 1 || !strings.Contains(errs[0].Error(), "another application") {
		t.Fatalf("reading derived value in a second application: %v", errs)
	}
}

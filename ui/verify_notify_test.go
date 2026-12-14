package ui

import (
	"context"
	"fmt"
	"image"
	"image/color"
	"math"
	"reflect"
	"runtime"
	"strings"
	"sync"
	"testing"
)

func notifyErrors(h *Headless) []string {
	var out []string
	for _, err := range h.Errors() {
		if strings.Contains(err.Error(), "AMBI_VERIFY_NOTIFY") {
			out = append(out, err.Error())
		}
	}
	return out
}

// A view whose state changes without Notify is reported once, at the first
// frame built afterwards, with the path to the first difference; once it
// renders again it is checked afresh.
func TestVerifyNotifyFindsMissingNotify(t *testing.T) {
	count, other := 0, 0
	counter := newView(func(cx *Cx) Element {
		return Div().ID("box").Child(Text(fmt.Sprint("n=", count)).ID("n"))
	})
	sibling := newView(func(cx *Cx) Element { return Text(fmt.Sprint("s=", other)) })
	root := newView(func(cx *Cx) Element {
		return Div().ID("root").Child(Embed(counter), Embed(sibling))
	})
	h := NewHeadless(root, HeadlessOptions{verifyNotify: true})
	defer h.Close()
	noErrors(t, h)
	bump := func(notifyCounter bool) {
		h.do(func() {
			count++
			other++
			h.w.invalidate(sibling)
			if notifyCounter {
				h.w.invalidate(counter)
			}
		})
	}
	bump(false)
	errs := notifyErrors(h)
	if len(errs) != 1 || !strings.Contains(errs[0], `view *ui.viewFunc under "root"`) ||
		!strings.Contains(errs[0], `at "box/n": *ui.TextElement.text: "n=0" -> "n=1"`) {
		t.Fatalf("errors %q", errs)
	}
	bump(false) // still the same stale output: not reported again
	if errs := notifyErrors(h); len(errs) != 1 {
		t.Fatalf("reported again: %q", errs)
	}
	bump(true) // renders again: current
	bump(false)
	if errs := notifyErrors(h); len(errs) != 2 {
		t.Fatalf("stale again, errors %q", errs)
	}
}

type notifyCard struct {
	ComponentBase
	src *int
}

func (c *notifyCard) Build(cx *Cx) Element { return Text(fmt.Sprint(*c.src)).ID("card") }

// A component that reads state through a pointer is rebuilt in a reused
// view and compared with its twin. The view's own output holds the same
// pointer: current.
func TestVerifyNotifyFindsStaleComponent(t *testing.T) {
	src, other := 1, 0
	owner := newView(func(cx *Cx) Element { return Div().ID("o").Child(&notifyCard{src: &src}) })
	sibling := newView(func(cx *Cx) Element { return Text(fmt.Sprint(other)) })
	h := NewHeadless(newView(func(cx *Cx) Element { return Div().Child(Embed(owner), Embed(sibling)) }), HeadlessOptions{verifyNotify: true})
	defer h.Close()
	noErrors(t, h)
	h.do(func() { src, other = 2, 1; h.w.invalidate(sibling) })
	errs := notifyErrors(h)
	if len(errs) != 1 || !strings.Contains(errs[0], `component *ui.notifyCard under "o" in view *ui.viewFunc built different output`) ||
		!strings.Contains(errs[0], `at "card": *ui.TextElement.text: "1" -> "2"`) {
		t.Fatalf("errors %q", errs)
	}
}

// Render that returns different outputs for the same state is reported
// when it runs, once per view and scope.
func TestVerifyNotifyFindsNonIdempotentRender(t *testing.T) {
	calls := 0
	v := newView(func(cx *Cx) Element { calls++; return Text(fmt.Sprint(calls)) })
	h := NewHeadless(v, HeadlessOptions{verifyNotify: true})
	defer h.Close()
	h.do(func() { h.w.invalidate(v) })
	errs := notifyErrors(h)
	if len(errs) != 1 || !strings.Contains(errs[0], "is not idempotent: Render ran twice") {
		t.Fatalf("errors %q", errs)
	}
}

func TestVerifyNotifyFindsUnstableImageSourceIdentity(t *testing.T) {
	png := readImageSourceFixture(t, "alpha.png")
	first, second := ImageBytes(png), ImageBytes(png)
	source := first
	v := newView(func(*Cx) Element {
		image := ImageFromSource(source).ID("unstable")
		// The first render and its twin differ; later renders stay stable.
		source = second
		return image
	})
	h := NewHeadless(v, HeadlessOptions{verifyNotify: true})
	defer h.Close()

	want := fmt.Sprintf(`at "unstable": *ui.ImageElement.resource.source.key.identity: %d -> %d`, first.key.identity, second.key.identity)
	if errs := h.Errors(); len(errs) != 1 || !strings.Contains(errs[0].Error(), "AMBI_VERIFY_NOTIFY:") ||
		!strings.Contains(errs[0].Error(), "is not idempotent: Render ran twice") || !strings.HasSuffix(errs[0].Error(), want) {
		t.Fatalf("errors %v, want one Notify diagnostic for %s", errs, want)
	}
}

// Running Render again changes no runtime state: every Cx effect is
// suppressed, and a Render that reads state the check reaches unchanged is
// not reported.
func TestVerifyNotifyChangesNoState(t *testing.T) {
	armed, other := false, 0
	ref := &Ref{}
	var target *viewFunc
	target = newView(func(cx *Cx) Element {
		if armed {
			cx.Notify()
			cx.NotifyView(target)
			cx.Focus("x")
			cx.ScrollIntoView("x", ScrollOptions{})
			cx.ScrollToIndex("x", 1, ScrollOptions{})
			cx.ScrollTo("x", 1, ScrollOptions{})
			ref.Focus(cx)
			cx.FlashScrollbars("x")
			ref.FlashScrollbars(cx)
			cx.RequestAnimationFrame()
			cx.Task("t", func(context.Context) func(*Cx) { panic("task ran") })
			cx.CancelTask("t")
			cx.Toast(Toast{Text: "toast"})
			_ = cx.Dispatch(menuTestCopy)
			cx.Handle().Update(func(*Cx) { panic("update ran") })
			cx.Handle().Go(func() func(*Cx) { panic("work ran") })
			cx.WebView("web").Navigate("https://example.com")
			*KeyedState[int](cx, "new") = 1
		}
		return Div().ID("x").Ref(ref).Child(Text("same"))
	})
	sibling := newView(func(cx *Cx) Element { return Text(fmt.Sprint(other)) })
	h := NewHeadless(newView(func(cx *Cx) Element { return Div().Child(Embed(target), Embed(sibling)) }), HeadlessOptions{verifyNotify: true})
	defer h.Close()
	noErrors(t, h)
	var renders, keyed int
	h.do(func() { renders, keyed = h.w.renders, len(h.w.keyed) })
	h.do(func() {
		armed = true // read only by the check: target is not notified
		other++
		h.w.invalidate(sibling)
	})
	h.do(func() {
		w := h.w
		e := w.views[target]
		switch {
		case w.renders != renders+1:
			t.Errorf("renders %d -> %d, want only the sibling", renders, w.renders)
		case len(w.keyed) != keyed:
			t.Errorf("keyed states %d -> %d", keyed, len(w.keyed))
		case e.dirty || w.needsFrame:
			t.Errorf("dirty %v, needsFrame %v", e.dirty, w.needsFrame)
		case w.focusAsked != "" || w.focusWant != "" || w.refAsk.focus != nil:
			t.Errorf("focus requested: %q %q", w.focusAsked, w.focusWant)
		case len(w.scrollCommands) != 0 || len(w.animViews) != 0 || len(w.toasts) != 0 || len(w.tasks) != 0:
			t.Errorf("scroll %d anim %d toasts %d tasks %d", len(w.scrollCommands), len(w.animViews), len(w.toasts), len(w.tasks))
		case len(w.scrollbarFlashes) != 0 || w.scrollbarVisualPending:
			t.Errorf("scrollbar flashes %d, visual pending %v", len(w.scrollbarFlashes), w.scrollbarVisualPending)
		case w.pending.Load() != 0 || len(w.app.queue) != 0:
			t.Errorf("pending %d, queued %d", w.pending.Load(), len(w.app.queue))
		}
	})
	noErrors(t, h)
}

func TestOutputDiff(t *testing.T) {
	v1, v2 := newView(nil), newView(nil)
	ref := &Ref{}
	nan := float32(math.NaN())
	for _, c := range []struct {
		name string
		a, b Element
		want string
	}{
		{"equal trees", Div().ID("a").Child(Text("x").Bold(), Embed(v1)), Div().ID("a").Child(Text("x").Bold(), Embed(v1)), ""},
		{"closures", Div().OnClick(func(*Cx) {}), Div().OnClick(func(*Cx) {}), ""},
		{"NaN", Div().Opacity(nan), Div().Opacity(nan), ""},
		{"same ref", Div().Ref(ref), Div().Ref(ref), ""},
		{"nil and empty children", Div(), Div().Child(), ""},
		{"text", Div().ID("a").Child(Div().Child(Text("x").ID("t"))), Div().ID("a").Child(Div().Child(Text("y").ID("t"))),
			`at "a/t": *ui.TextElement.text: "x" -> "y"`},
		{"unnamed child", Div().ID("a").Child(Div().Child(Text("x"))), Div().ID("a").Child(Div().Child(Text("y"))),
			`at "a": *ui.DivElement.children[0] *ui.DivElement.children[0] *ui.TextElement.text: "x" -> "y"`},
		{"style", Div().Opacity(0.5), Div().Opacity(0.25), "*ui.DivElement.style.opacity: 0.5 -> 0.25"},
		{"handler set", Div().OnClick(func(*Cx) {}), Div(), "*ui.DivElement.onClick: func -> nil"},
		{"child count", Div().Child(Text("x")), Div().Child(Text("x"), Text("y")), "*ui.DivElement.children: len 1 -> len 2"},
		{"element type", Div().Child(Text("x")), Div().Child(Div()), "*ui.DivElement.children[0]: *ui.TextElement -> *ui.DivElement"},
		{"view identity", Embed(v1), Embed(v2), "*ui.embedEl.view: a different *ui.viewFunc"},
		{"ref identity", Div().Ref(ref), Div().Ref(&Ref{}), "*ui.DivElement.ref: a different *ui.Ref"},
		{"nil", Div(), nil, "*ui.DivElement -> nil"},
	} {
		if got := outputDiff(c.a, c.b); got != c.want {
			t.Errorf("%s: got %q, want %q", c.name, got, c.want)
		}
	}
}

// Pointer cycles end the comparison; maps compare by key.
func TestOutputDiffCyclesAndMaps(t *testing.T) {
	type node struct {
		next *node
		m    map[string]int
	}
	a, b := &node{m: map[string]int{"k": 1}}, &node{m: map[string]int{"k": 1}}
	a.next, b.next = a, b
	d := outputDiffer{}
	if !d.equal(reflect.ValueOf(a), reflect.ValueOf(b)) {
		t.Fatalf("cyclic equal values differ: %s", d.report)
	}
	b.m["k"] = 2
	d = outputDiffer{}
	if d.equal(reflect.ValueOf(a), reflect.ValueOf(b)) || d.report != `.m["k"]: 1 -> 2` {
		t.Fatalf("map difference: %q", d.report)
	}
}

// A handle made by Render run again is a no-op only within that run: once
// it returns the handle works, as the app may keep it. Calls on other
// handles, from any goroutine, are never suppressed by a run.
func TestVerifyNotifyKeepsHandles(t *testing.T) {
	var first, last *Handle
	v := newView(func(cx *Cx) Element {
		if first == nil {
			first = cx.Handle()
		}
		last = cx.Handle()
		return Text("x")
	})
	h := NewHeadless(v, HeadlessOptions{verifyNotify: true})
	defer h.Close()
	noErrors(t, h)
	if first.rerun != 0 || last.rerun == 0 {
		t.Fatalf("handles made by Render %d and by its run again %d", first.rerun, last.rerun)
	}
	updates := 0
	h.do(func() {
		h.w.rerunning.Store(last.rerun) // as if a call came during that run
		first.Update(func(*Cx) { updates++ })
		last.Update(func(*Cx) { updates += 10 })
		h.w.rerunning.Store(0)
	})
	last.Update(func(*Cx) { updates += 100 })
	h.Settle()
	if updates != 101 {
		t.Fatalf("updates %d, want 101: the first handle's and, after the run, the kept handle's", updates)
	}
}

//go:noinline
func deepStackOther() {}

//go:noinline
func deepStackSentinel(depth int, fn func() bool) bool {
	if depth > 0 {
		return deepStackCall(depth-1, fn)
	}
	return fn()
}

//go:noinline
func deepStackCall(depth int, fn func() bool) bool {
	if depth <= 0 {
		return fn()
	}
	return deepStackCall(depth-1, fn)
}

func TestValueStackContainsDeepCallStack(t *testing.T) {
	sentinel := reflect.ValueOf(deepStackSentinel).Pointer()
	other := reflect.ValueOf(deepStackOther).Pointer()
	for _, depth := range []int{1, 32, 48} {
		t.Run(fmt.Sprintf("depth-%d", depth), func(t *testing.T) {
			var foundSentinel, foundOther bool
			ok := deepStackSentinel(depth, func() bool {
				foundSentinel = valueStackContains(sentinel)
				foundOther = valueStackContains(other)
				return foundSentinel
			})
			if !ok || !foundSentinel {
				t.Fatalf("depth %d: expected valueStackContains to find deepStackSentinel", depth)
			}
			if foundOther {
				t.Fatalf("depth %d: unexpectedly matched unrelated function", depth)
			}
		})
	}
}

func TestOutputDiffImageDataConcurrentNoRaceAndSubInvariant(t *testing.T) {
	pix1 := image.NewRGBA(image.Rect(0, 0, 4, 4))
	pix1.SetRGBA(0, 0, color.RGBA{R: 255, A: 255})
	pix2 := image.NewRGBA(image.Rect(0, 0, 4, 4))
	pix2.SetRGBA(0, 0, color.RGBA{G: 255, A: 255})

	img1 := NewImage(pix1)
	img2 := NewImage(pix2)
	// Subscribed live copy vs shallow value copy must compare equal regardless of subscription changes.
	shallowCopy := *img1

	var show Value[bool]
	show.Set(true)
	h := NewHeadless(newView(func(cx *Cx) Element {
		vis := show.Get(cx)
		return Canvas(func(p *Painter) {
			if vis {
				p.DrawImage(img1, Rect{0, 0, 16, 16})
			}
		}).Size(24)
	}), HeadlessOptions{Width: 32, Height: 32})
	defer h.Close()

	if img1.subCount() != 1 {
		t.Fatalf("initial subCount = %d, want 1", img1.subCount())
	}
	if d := outputDiff(Image(img1), Image(&shallowCopy)); d != "" {
		t.Fatalf("subscription state caused false outputDiff between value copy and live img: %q", d)
	}
	if !sameOutput(Image(img1), Image(&shallowCopy)) {
		t.Fatal("sameOutput returned false for subscribed ImageData vs value copy")
	}
	if d := outputDiff(Image(img1), Image(img2)); !strings.Contains(d, ".key:") {
		t.Fatalf("distinct ImageData diff = %q, want .key diff", d)
	}

	// Struct holding value-copied ImageData also ignores subs and stays race-free.
	if sameOutput(Div().Child(Image(img1)), Div().Child(Image(img2))) {
		t.Fatal("sameOutput returned true for distinct ImageData")
	}

	// Concurrently toggle Canvas subscription & call img2.Update while diffing img1, &shallowCopy, img2.
	stop := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(3)
	go func() {
		defer wg.Done()
		for i := range 50 {
			h.do(func() { show.Set(i%2 == 0) })
			h.Settle()
		}
		close(stop)
	}()
	go func() {
		defer wg.Done()
		for {
			select {
			case <-stop:
				return
			default:
				if d := outputDiff(Image(img1), Image(&shallowCopy)); d != "" {
					t.Errorf("concurrent sub toggle caused false diff: %q", d)
				}
				_ = outputDiff(Image(img1), Image(img2))
				_ = sameOutput(Image(img1), Image(img2))
				// Yield so single-threaded cooperative runtimes (js/wasm) can
				// run the mutator goroutine that closes stop.
				runtime.Gosched()
			}
		}
	}()
	go func() {
		defer wg.Done()
		for i := range 80 {
			c := image.NewRGBA(image.Rect(0, 0, 4+i%3, 4))
			img2.Update(c)
		}
	}()
	wg.Wait()

	// Updating shallowCopy updates its version and must report .version difference against img1.
	shallowCopy.Update(pix2)
	if d := outputDiff(Image(img1), Image(&shallowCopy)); !strings.Contains(d, ".version:") {
		t.Fatalf("after copy Update, outputDiff = %q, want .version diff", d)
	}
}

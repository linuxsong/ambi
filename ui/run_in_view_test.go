package ui

import (
	"fmt"
	"strings"
	"testing"
)

func TestRunInViewInvalidation(t *testing.T) {
	for _, observed := range []bool{false, true} {
		t.Run(fmt.Sprintf("observed=%t", observed), func(t *testing.T) {
			var owner *Handle
			var count Value[int]
			calls := 0
			child := &observedTestView{viewFunc: newView(func(*Cx) Element {
				return Button("run", "Run").OnClick(func(event *Cx) {
					before := calls
					event.RunInView(owner, func(cx *Cx) {
						calls++
						switch calls {
						case 2:
							count.Set(1)
						case 3:
							cx.Notify()
						}
					})
					if calls != before+1 {
						t.Error("callback did not run synchronously")
					}
				})
			})}
			view := newView(func(cx *Cx) Element {
				owner = cx.Handle()
				return Div().Column().Child(Text(fmt.Sprint(count.Get(cx))).ID("count"), Embed(child))
			})
			var root View = view
			if observed {
				root = &observedTestView{viewFunc: view}
			}
			h := headless(t, root)
			want := h.Renders()
			for i := range 3 {
				must(t, h.Click("run"))
				if i != 0 || !observed {
					want++
				}
				if got := h.Renders(); got != want {
					t.Fatalf("click %d: %d renders, want %d", i+1, got, want)
				}
			}
			noErrors(t, h)
		})
	}
}

func TestRunInViewVerifyNotify(t *testing.T) {
	count := 0
	root := &observedTestView{viewFunc: newView(func(*Cx) Element {
		return Text(fmt.Sprint(count)).ID("count")
	})}
	h := NewHeadless(root, HeadlessOptions{verifyNotify: true})
	defer h.Close()
	// No outer handler to schedule the audit on behalf of RunInView.
	h.do(func() {
		cx := h.w.nodeContext(h.w.presented.root)
		cx.RunInView(cx.Handle(), func(*Cx) { count++ })
	})
	if errs := notifyErrors(h); len(errs) != 1 || !strings.Contains(errs[0], "without Notify") {
		t.Fatalf("missing notification audit: %v", errs)
	}
}

func TestRunInViewTargetAndUntrackedReads(t *testing.T) {
	var value Value[int]
	derived := Derive(func(at ReadContext) int { return value.Get(at) + 1 })
	var animated Animated[float32]
	var owner *Handle
	calls, builds := 0, 0
	child := &observedTestView{viewFunc: newView(func(*Cx) Element {
		return WithTheme(DarkTheme(), func(*Cx) Element {
			return Button("run", "Run").OnClick(func(event *Cx) {
				event.RunInView(owner, func(cx *Cx) {
					calls++
					if cx.view != owner.view || cx.ID("body/run") != "panel/body/run" {
						t.Errorf("wrong owner or ID scope: %q", cx.ID("body/run"))
					}
					if cx.trackDeps || cx.valuePhase != valueUntracked || cx.valueComponent != nil || cx.scoped {
						t.Error("callback inherited construction state")
					}
					if cx.LayoutDirection() != LayoutDirectionRightToLeft || cx.direction != event.direction ||
						cx.Theme().Background != DarkTheme().Background || cx.Modifiers() != ModShift {
						t.Error("lost target direction, theme or modifiers")
					}
					if cx.WindowSize() != (Size{400, 300}) || value.Get(cx) != 0 ||
						derived.Get(cx) != 1 || animated.Value(cx) != 0 {
						t.Error("unexpected event read")
					}
				})
			})
		})
	})}
	component := &boundaryCallback{build: func(cx *Cx) Element {
		if !cx.w.rechecking && !cx.w.verifying() {
			builds++
			owner = cx.Handle()
		}
		return Embed(child)
	}}
	host := &observedTestView{viewFunc: newView(func(*Cx) Element {
		return Div().ID("body").Child(component)
	})}
	h := headless(t, newView(func(*Cx) Element { return Div().ID("panel").Child(Embed(host)) }))
	h.Run(func(*App) { h.Window().SetLayoutDirection(LayoutDirectionRightToLeft) })
	must(t, h.ClickWith("panel/body/run", ModShift))
	if calls != 1 || builds != 1 {
		t.Fatalf("got %d callbacks and %d builds, want one of each", calls, builds)
	}
	h.do(func() {
		e := h.w.views[host]
		c := e.comps[component]
		if e.windowDeps != 0 || e.readFlags&viewReadTheme != 0 || e.readDirection != LayoutDirectionAutomatic ||
			c.readFlags&viewReadTheme != 0 || c.readDirection != LayoutDirectionAutomatic {
			t.Error("event subscribed to the window environment")
		}
		for _, s := range []*valueSource{&value.source, &derived.node.source, &animated.source} {
			if s.app.Load() != nil || s.hasReaders() {
				t.Error("event bound or subscribed to an observable")
			}
		}
	})
	noErrors(t, h)
	h.Close()
	other := headless(t, newView(func(cx *Cx) Element { return Text(fmt.Sprint(value.Get(cx))) }))
	noErrors(t, other)
	if domain := value.source.app.Load(); domain == nil || domain != other.app.values {
		t.Fatal("second application did not bind the value")
	}
}

func TestRunInViewRejectsInvalidContexts(t *testing.T) {
	var render, build *Cx
	reject := func(*Cx) { t.Error("unexpected callback") }
	check := func(cx *Cx, saved **Cx) {
		cx.RunInView(cx.Handle(), reject)
		// An untracked context cannot bypass the window's current phase.
		(&Cx{w: cx.w}).RunInView(cx.Handle(), reject)
		if !cx.w.rechecking && !cx.w.verifying() {
			*saved = cx
		}
	}
	h := headless(t, newView(func(cx *Cx) Element {
		check(cx, &render)
		return &boundaryCallback{build: func(cx *Cx) Element {
			check(cx, &build)
			return Div()
		}}
	}))
	var other *Handle
	h.Run(func(app *App) {
		app.OpenWindow(WindowOptions{}, newView(func(cx *Cx) Element {
			other = cx.Handle()
			return Div()
		}))
	})
	if render == nil || build == nil || other == nil {
		t.Fatal("missing construction context or other window")
	}
	h.do(func() {
		event := h.w.nodeContext(h.w.presented.root)
		owner := event.Handle()
		seq, otherSeq := h.w.fullDirtySeq, other.w.fullDirtySeq
		render.RunInView(owner, reject)
		build.RunInView(owner, reject)
		event.RunInView(other, reject)
		event.RunInView(nil, reject)
		event.RunInView(owner, nil)
		event.RunInView(&Handle{w: h.w}, reject)
		(*Cx)(nil).RunInView(owner, reject)
		(&Cx{}).RunInView(owner, reject)
		if h.w.fullDirtySeq != seq || other.w.fullDirtySeq != otherSeq {
			t.Error("invalid call scheduled a frame")
		}
	})
	noErrors(t, h)
}

func TestRunInViewOwnerLeavesDuringCallback(t *testing.T) {
	for _, closeWindow := range []bool{false, true} {
		t.Run(fmt.Sprintf("close=%t", closeWindow), func(t *testing.T) {
			show := true
			child := emptyView()
			root := newView(func(*Cx) Element {
				if show {
					return Div().Child(Embed(child))
				}
				return Div()
			})
			h := headless(t, root)
			h.do(func() {
				w := h.w
				event := w.nodeContext(w.presented.root)
				owner := &Handle{w: w, view: child}
				entry := w.views[child]
				if entry == nil {
					t.Error("child was never mounted")
					return
				}
				var after uint64
				event.RunInView(owner, func(cx *Cx) {
					if closeWindow {
						cx.Window().Close()
					} else {
						show = false
						w.invalidate(root)
						w.produceFrame(true)
					}
					after = w.fullDirtySeq
				})
				if !w.closed && w.views[child] != nil {
					t.Error("owner did not leave")
				}
				event.RunInView(owner, func(*Cx) { t.Error("called a removed owner") })
				if entry.dirty || w.fullDirtySeq != after {
					t.Error("removed owner received an implicit notification")
				}
			})
			noErrors(t, h)
		})
	}
}

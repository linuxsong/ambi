package ui

import (
	"errors"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/linuxsong/ambi/agent"
	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/scene"
)

var (
	lifecycleShow   = NewAction("lifecycletest.show", Interact)
	lifecycleNew    = NewAction("lifecycletest.new", Mutate)
	lifecycleOrphan = NewAction("lifecycletest.orphan", Interact)
)

func emptyView() View { return newView(func(*Cx) Element { return Div() }) }

func TestQuitOnLastWindowClosed(t *testing.T) {
	for _, quit := range []bool{true, false} {
		var log []string
		h := NewHeadless(emptyView(), HeadlessOptions{OnClosed: func() { log = append(log, "closed") }})
		t.Cleanup(h.Close)
		h.Run(func(a *App) {
			a.SetQuitOnLastWindowClosed(quit)
			a.OnQuit(func() { log = append(log, "quit") })
		})
		if !h.RequestClose() {
			t.Fatal("window did not close")
		}
		want := []string{"closed"}
		if quit {
			want = []string{"quit", "closed"}
		}
		var quitting bool
		h.do(func() { quitting = h.app.quitting })
		if !slices.Equal(log, want) || quitting != quit {
			t.Errorf("quit=%v: log %v (want %v), quitting %v", quit, log, want, quitting)
		}
	}
}

func TestHiddenWindowCountsAsOpen(t *testing.T) {
	quits := 0
	h := headless(t, emptyView())
	h.Run(func(a *App) {
		a.OnQuit(func() { quits++ })
		a.OpenWindow(WindowOptions{Title: "Settings"}, emptyView())
	})
	h.do(func() { h.Window().Hide() })
	if !h.Windows()[1].RequestClose() {
		t.Fatal("second window did not close")
	}
	if quits != 0 {
		t.Fatal("closing the last visible window quit while a hidden window is open")
	}
	if !h.RequestClose() || quits != 1 {
		t.Fatalf("closing the hidden last window: quits %d", quits)
	}
}

func TestQuitRequest(t *testing.T) {
	var log []string
	allow := false
	h := NewHeadless(emptyView(), HeadlessOptions{
		OnCloseRequest: func(*Cx) bool { log = append(log, "close?"); return true },
		OnClosed:       func() { log = append(log, "closed") },
	})
	t.Cleanup(h.Close)
	h.Run(func(a *App) {
		a.OnQuitRequest(func() bool { log = append(log, "quit?"); return allow })
		a.OnQuit(func() { log = append(log, "quit") })
	})
	renders := h.Renders()
	if h.RequestQuit() || !h.Visible() {
		t.Fatal("quit although OnQuitRequest refused")
	}
	if h.Renders() == renders {
		t.Error("the root view was not rendered again after OnQuitRequest")
	}
	h.do(func() { allow = true })
	if !h.RequestQuit() || h.Visible() {
		t.Fatal("did not quit")
	}
	h.Run(func(a *App) { a.Quit() }) // OnQuit runs once
	if want := []string{"quit?", "quit?", "quit", "closed"}; !slices.Equal(log, want) {
		t.Fatalf("log %v, want %v", log, want)
	}
}

func TestQuitDoesNotAsk(t *testing.T) {
	asked, quits := 0, 0
	h := headless(t, emptyView())
	h.Run(func(a *App) {
		a.OnQuitRequest(func() bool { asked++; return false })
		a.OnQuit(func() { quits++ })
		a.Quit()
	})
	if asked != 0 || quits != 1 || h.Visible() {
		t.Fatalf("asked %d, quits %d, visible %v", asked, quits, h.Visible())
	}
}

func TestTerminateQuitsAtOnce(t *testing.T) {
	asked := 0
	var log []string
	h := NewHeadless(emptyView(), HeadlessOptions{OnClosed: func() { log = append(log, "closed") }})
	t.Cleanup(h.Close)
	h.Run(func(a *App) {
		a.OnQuitRequest(func() bool { asked++; return false })
		a.OnQuit(func() { log = append(log, "quit") })
	})
	var windows int
	h.do(func() {
		(*appEvents)(h.app).Terminate()
		windows = len(h.app.windows)
	})
	if asked != 0 || windows != 0 || !slices.Equal(log, []string{"quit", "closed"}) {
		t.Fatalf("asked %d, windows %d, log %v", asked, windows, log)
	}
}

func TestReopen(t *testing.T) {
	h := headless(t, emptyView())
	h.do(func() {
		if (*appEvents)(h.app).Reopen(false) {
			t.Error("reopen handled without OnActivation")
		}
	})
	var got []bool
	h.Run(func(a *App) {
		a.OnActivation(func(ev ActivationEvent) {
			if ev.Kind != ActivationReopen {
				return
			}
			got = append(got, ev.HasVisibleWindows)
			a.Windows()[0].Activate()
		})
	})
	h.do(func() { h.Window().Hide() })
	h.Activate(ActivationEvent{Kind: ActivationReopen, HasVisibleWindows: false})
	if !slices.Equal(got, []bool{false}) || !h.Visible() {
		t.Fatalf("reopen: got %v, visible %v", got, h.Visible())
	}
	h.do(func() {
		if !(*appEvents)(h.app).Reopen(true) {
			t.Error("reopen not handled with OnActivation")
		}
	})
}

func TestWindowHideKeepsFrames(t *testing.T) {
	n, closed := 0, 0
	v := newView(func(*Cx) Element { return Div().Child(Text(strconv.Itoa(n))) })
	h := NewHeadless(v, HeadlessOptions{OnClosed: func() { closed++ }})
	t.Cleanup(h.Close)
	h.do(func() { h.Window().Activate() })
	h.do(func() { h.Window().Hide() })
	if h.Visible() || h.Active() {
		t.Fatalf("hidden window: visible %v, active %v", h.Visible(), h.Active())
	}
	rev := h.Rev()
	h.do(func() { n = 1; h.w.invalidate(v) })
	if h.Rev() == rev {
		t.Fatal("a hidden window did not commit the new frame")
	}
	h.do(func() { h.Window().Activate() })
	if !h.Visible() || !h.Active() {
		t.Fatalf("activated window: visible %v, active %v", h.Visible(), h.Active())
	}
	h.do(func() { h.Window().Hide(); h.Window().Hide(); h.Window().Close() })
	if closed != 1 || h.Visible() {
		t.Fatalf("closing a hidden window: closed %d", closed)
	}
	h.do(func() { h.Window().Activate(); h.Window().Hide() }) // no-ops once closed
	if h.Visible() {
		t.Fatal("a closed window became visible")
	}
}

func TestHeadlessHiddenInputAndLogicalFrames(t *testing.T) {
	moves, wheels, clicks, leaves := 0, 0, 0, 0
	label := "before"
	v := newView(func(*Cx) Element {
		return Div().ID("pad").Size(120).Role(RoleButton).Label(label).
			OnPointerMove(func(*Cx, PointerEvent) bool { moves++; return false }).
			OnPointerLeave(func(*Cx, PointerEvent) { leaves++ }).
			OnWheel(func(*Cx, WheelEvent) bool { wheels++; return true }).
			OnClick(func(*Cx) { clicks++ })
	})
	h := NewHeadless(v, HeadlessOptions{Hidden: true})
	defer h.Close()
	rev := h.Rev()
	update(h, v, func() { label = "after" })
	if n := h.Find("pad"); n == nil || n.Label != label || h.Rev() == rev {
		t.Fatalf("hidden window did not commit the new label: %+v", n)
	}
	must(t, h.Hover("pad"))
	must(t, h.Scroll("pad", 10))
	must(t, h.Click("pad"))
	must(t, h.RightClick("pad"))
	must(t, h.MiddleClick("pad"))
	if moves != 0 || wheels != 0 || clicks != 0 {
		t.Fatalf("hidden: moves %d, wheels %d, clicks %d", moves, wheels, clicks)
	}
	h.do(h.Window().Activate)
	must(t, h.Scroll("pad", 10))
	h.PressAt(20, 20)
	h.do(h.Window().Hide)
	h.ReleaseAt(20, 20)
	h.LeaveWindow()
	if moves != 1 || wheels != 1 || clicks != 0 || leaves != 1 {
		t.Fatalf("hide during press: moves %d, wheels %d, clicks %d, leaves %d", moves, wheels, clicks, leaves)
	}
	noErrors(t, h)
}

func TestHiddenOption(t *testing.T) {
	h := NewHeadless(newView(func(*Cx) Element { return Div().ID("root") }), HeadlessOptions{Hidden: true})
	t.Cleanup(h.Close)
	if h.Visible() || h.Find("root") == nil {
		t.Fatalf("hidden at start: visible %v, tree %v", h.Visible(), h.Tree())
	}
	h.do(func() { h.Window().Activate() })
	if !h.Visible() {
		t.Fatal("Activate did not show the window")
	}
}

type lifecycleWindow struct {
	fakeWindow
	frameRequests, hides, activates int
}

func (w *lifecycleWindow) RequestFrame() { w.frameRequests++ }
func (w *lifecycleWindow) Hide()         { w.hides++ }
func (w *lifecycleWindow) Activate()     { w.activates++ }

type countingSurface struct{ renders int }

func (s *countingSurface) Configure(int, int) error { return nil }
func (s *countingSurface) Render(*scene.Scene, scene.GlyphRasterizer) error {
	s.renders++
	return nil
}
func (s *countingSurface) Close() {}

// A window hidden by the platform commits frames without presenting them,
// and presents the latest one when it is shown again.
func TestHiddenWindowPresentsNothing(t *testing.T) {
	n := 0
	v := newView(func(*Cx) Element { return Div().Child(Text(strconv.Itoa(n))) })
	h := headless(t, v)
	pw, s := &lifecycleWindow{}, &countingSurface{}
	h.do(func() {
		w := h.w
		w.plat, w.surface = pw, s
		defer func() { w.plat, w.surface, w.needsFrame = nil, nil, false }()
		ph := (*platformHandler)(w)
		frame := func(next int) {
			n = next
			w.invalidate(v)
			w.produceFrame(true)
		}
		w.handle.Hide()
		if pw.hides != 1 || w.handle.Visible() {
			t.Fatalf("Hide: platform hides %d, visible %v", pw.hides, w.handle.Visible())
		}
		// Not hidden by the platform yet (macOS leaves full screen first).
		frame(1)
		if s.renders != 1 {
			t.Fatalf("before the platform hid the window: renders %d", s.renders)
		}
		ph.VisibilityChanged(false)
		rev := w.semRev
		frame(2)
		ph.Frame(platform.FrameInfo{}) // a stray frame callback shows nothing either
		if s.renders != 1 || w.semRev == rev || !w.visualStale || w.retryPending {
			t.Fatalf("hidden: renders %d, rev %d -> %d, stale %v, retry %v", s.renders, rev, w.semRev, w.visualStale, w.retryPending)
		}
		w.handle.Activate()
		requests := pw.frameRequests
		ph.VisibilityChanged(true)
		if pw.activates != 1 || pw.frameRequests != requests+1 {
			t.Fatalf("shown: activates %d, frame requests %d -> %d", pw.activates, requests, pw.frameRequests)
		}
		ph.Frame(platform.FrameInfo{})
		if s.renders != 2 || w.visualStale {
			t.Fatalf("shown: renders %d, stale %v", s.renders, w.visualStale)
		}
	})
}

// Application-level handlers run while no window is open get a context
// whose window operations do nothing.
func TestCxWithoutWindow(t *testing.T) {
	h := headless(t, emptyView())
	h.do(func() {
		cx := &Cx{w: h.app.appContext()}
		if cx.Window() != nil || cx.App() != h.app || cx.Theme() == nil {
			t.Fatal("context accessors")
		}
		rv := reflect.ValueOf(cx)
		for i := 0; i < rv.NumMethod(); i++ {
			m := rv.Type().Method(i)
			args := make([]reflect.Value, m.Type.NumIn()-1)
			for j := range args {
				args[j] = reflect.Zero(m.Type.In(j + 1))
				if m.Type.In(j+1) == reflect.TypeFor[ActionCall]() {
					args[j] = reflect.ValueOf(ActionCall(lifecycleOrphan))
				}
			}
			func() {
				defer func() {
					if p := recover(); p != nil {
						t.Errorf("Cx.%s without a window: panic %v", m.Name, p)
					}
				}()
				rv.Method(i).Call(args)
			}()
		}
		r := &Ref{}
		r.Focus(cx)
		r.ScrollIntoView(cx, ScrollOptions{})
		r.ScrollToIndex(cx, 1, ScrollOptions{})
		r.ScrollTo(cx, 1, ScrollOptions{})
		*KeyedState[int](cx, "k") = 1
		cx.Handle().Update(func(*Cx) { t.Error("Handle.Update ran without a window") })
	})
	found := false
	for _, err := range h.Errors() {
		found = found || errors.Is(err, errNoWindow) && strings.Contains(err.Error(), "Task")
	}
	if !found {
		t.Errorf("Task without a window was not reported: %v", h.Errors())
	}
}

func agentCode(t *testing.T, err error, code string) {
	t.Helper()
	var ae *agent.Error
	if !errors.As(err, &ae) || ae.Code != code {
		t.Fatalf("got %v, want %s", err, code)
	}
}

func TestAgentHiddenWindow(t *testing.T) {
	val := ""
	h := headless(t, newView(func(*Cx) Element {
		return Div().ID("root").Child(TextField("name", val).OnChange(func(_ *Cx, s string) { val = s }))
	}))
	shown := 0
	h.Run(func(a *App) {
		a.On(lifecycleShow.Handle(func(cx *Cx) error { shown++; cx.Window().Activate(); return nil }))
	})
	h.do(func() { h.Window().Hide() })
	c := h.Agent()
	hello, err := c.Hello(agent.HelloParams{Client: "test", Capabilities: []string{agent.CapMutate}})
	if err != nil || len(hello.Windows) != 1 || !hello.Windows[0].Hidden {
		t.Fatalf("hello %+v, %v", hello, err)
	}
	obs, err := c.Observe(agent.ObserveParams{})
	if err != nil || obs.Tree.Find("root/name") == nil {
		t.Fatalf("observe a hidden window: %v", err)
	}
	act := func(op string, value string) error {
		obs, err := c.Observe(agent.ObserveParams{})
		if err != nil {
			t.Fatal(err)
		}
		p := agent.ActParams{Rev: obs.Rev, Target: "root/name", Op: op}
		if value != "" {
			p.Value = []byte(strconv.Quote(value))
		}
		_, err = c.Act(p)
		return err
	}
	err = act(agent.OpFocus, "")
	agentCode(t, err, agent.ErrDenied)
	if !strings.Contains(err.Error(), "hidden") {
		t.Errorf("denial does not say why: %v", err)
	}
	h.Run(func(a *App) { a.SetAgentHiddenWindowCapability(Interact) })
	if err := act(agent.OpFocus, ""); err != nil {
		t.Fatalf("focus with Interact allowed: %v", err)
	}
	agentCode(t, act(agent.OpSetValue, "x"), agent.ErrDenied)
	h.Run(func(a *App) { a.SetAgentHiddenWindowCapability(Mutate) })
	if err := act(agent.OpSetValue, "x"); err != nil || val != "x" {
		t.Fatalf("set_value with Mutate allowed: %v, value %q", err, val)
	}
	h.Run(func(a *App) { a.SetAgentHiddenWindowCapability(Read) })
	_, err = c.Invoke(agent.InvokeParams{Action: "lifecycletest.show"})
	agentCode(t, err, agent.ErrDenied)
	if shown != 0 || h.Visible() {
		t.Fatalf("invoke on hidden window succeeded at Read limit: shown %d visible %v", shown, h.Visible())
	}
	h.Run(func(a *App) { a.SetAgentHiddenWindowCapability(Interact) })
	if _, err := c.Invoke(agent.InvokeParams{Action: "lifecycletest.show"}); err != nil || shown != 1 || !h.Visible() {
		t.Fatalf("invoke on a hidden window: %v, shown %d", err, shown)
	}
	if err := act(agent.OpSetValue, "y"); err != nil || val != "y" {
		t.Fatalf("act on the shown window: %v", err)
	}
}

func TestAgentInvokeWithoutWindow(t *testing.T) {
	h := headless(t, emptyView())
	noWindow, opened := false, 0
	h.Run(func(a *App) {
		a.SetQuitOnLastWindowClosed(false)
		a.On(lifecycleNew.Handle(func(cx *Cx) error {
			noWindow = cx.Window() == nil
			opened++
			a.OpenWindow(WindowOptions{Title: "New"}, emptyView())
			return nil
		}))
	})
	c := h.Agent()
	if _, err := c.Hello(agent.HelloParams{Client: "test", Capabilities: []string{agent.CapMutate}}); err != nil {
		t.Fatal(err)
	}
	if !h.RequestClose() {
		t.Fatal("window did not close")
	}
	_, err := c.Invoke(agent.InvokeParams{Action: "lifecycletest.new", Target: "x"})
	agentCode(t, err, agent.ErrNotFound)
	_, err = c.Invoke(agent.InvokeParams{Action: "lifecycletest.orphan"})
	agentCode(t, err, agent.ErrNotFound)
	if _, err := c.Invoke(agent.InvokeParams{Action: "lifecycletest.new"}); err != nil {
		t.Fatal(err)
	}
	var windows int
	h.do(func() { windows = len(h.app.windows) })
	if !noWindow || opened != 1 || windows != 1 {
		t.Fatalf("handler without window: nil window %v, opened %d, windows %d", noWindow, opened, windows)
	}
}

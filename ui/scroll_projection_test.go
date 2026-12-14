package ui

import (
	"fmt"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/linuxsong/ambi/agent"
	"github.com/linuxsong/ambi/internal/platform"
)

type scrollProjectionWindow struct {
	webFrameProbe
	ax *platform.AXNode
}

func (*scrollProjectionWindow) PublishesAccessibility() bool { return true }
func (p *scrollProjectionWindow) SetAccessibility(n *platform.AXNode) {
	p.ax = n
}

// A skipped presentation still publishes one scroll position to hit testing,
// Agents, accessibility and native hosts.
func TestSmoothScrollPublishesOneGeometry(t *testing.T) {
	clicked := -1
	root := newView(func(*Cx) Element {
		view := Div().ID("scroll").Column().SizeFull().OverflowYScroll()
		for i := range 12 {
			view.Child(Div().ID(fmt.Sprint(i)).Height(32).Shrink(0).Role(RoleButton).
				Label(fmt.Sprint("Row ", i)).OnClick(func(*Cx) { clicked = i }))
		}
		return view.Child(WebView("host").Absolute().Left(240).Top(120).Size(64))
	})
	h := NewHeadless(root, HeadlessOptions{Width: 350, Height: 160, ManualClock: true, verifyIncremental: true})
	defer h.Close()
	h.Run(func(a *App) {
		th := LightTheme()
		th.DurationFast, th.EasingStandard = 200*time.Millisecond, Linear
		a.SetTheme(th)
	})
	probe := &scrollProjectionWindow{}
	var semBounds [4]float32
	var revision uint64
	h.do(func() {
		w := h.w
		w.plat, w.surface = probe, probe
		defer func() { w.plat, w.surface, w.needsFrame = nil, nil, false }()
		w.invalidate(root)
		w.produceFrame(true)
		(&Cx{w: w, view: root}).ScrollTo("scroll", 140, ScrollOptions{Smooth: true})
		w.produceFrame(true)
		old := w.presented
		ax := probe.ax
		hosts := slices.Clone(probe.committed)
		revision = w.semRev
		probe.nextError = errSkipped
		*h.app.clock = h.app.clock.Add(60 * time.Millisecond)
		w.stepAnimation()
		w.produceFrame(true)
		if w.presented == old || probe.ax == ax || reflect.DeepEqual(probe.committed, hosts) || !w.visualStale {
			t.Errorf("skipped frame did not publish geometry: frame changed=%v AX changed=%v native=%+v", w.presented != old, probe.ax != ax, probe.committed)
		}
		f := w.presented
		if w.semRev != revision || f.byID.get("scroll").scroll.Y != 42 {
			t.Errorf("committed offset %v with revision %d, want 42 at revision %d", f.byID.get("scroll").scroll.Y, w.semRev, revision)
		}
		if r, ok := axWindowRect(probe.ax, "scroll/1"); !ok || r.Y != -10 {
			t.Errorf("AX row did not follow the sampled offset: %v", r)
		}
		if len(probe.committed) != 1 || probe.committed[0].Rect.Y != 78 || probe.rejected != 1 {
			t.Errorf("native host did not follow the committed offset: %+v, %d rejected", probe.committed, probe.rejected)
		}
		if n := f.windowSem().Find("scroll/1"); n != nil {
			semBounds = n.Bounds
		}
	})
	if semBounds[1] != -10 {
		t.Fatalf("semantic row bounds %v", semBounds)
	}
	client, _ := agentHello(t, h, agent.CapInteract)
	obs, err := client.Observe(agent.ObserveParams{})
	must(t, err)
	if n := obs.Tree.Find("scroll/1"); n == nil || n.Bounds != semBounds || n.Role != "button" || len(n.Actions) == 0 {
		t.Fatalf("Agent did not see the committed row: %+v", n)
	}
	h.ClickAt(18, 18)
	if clicked != 1 {
		t.Fatalf("hit row %d, want 1 at the sampled offset", clicked)
	}
	noErrors(t, h)
}

// axWindowRect returns the window bounds of the AX node with the ID: the
// shifts of the scroll containers above it added (platform.AXNode.Scroller).
func axWindowRect(n *platform.AXNode, id string) (Rect, bool) {
	if n == nil {
		return Rect{}, false
	}
	if n.ID == id {
		return Rect{n.X, n.Y, n.W, n.H}, true
	}
	for _, c := range n.Children {
		if r, ok := axWindowRect(c, id); ok {
			if n.Scroller {
				r = r.translate(Point{n.ShiftX, n.ShiftY})
			}
			return r, true
		}
	}
	return Rect{}, false
}

package ui

import (
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/linuxsong/ambi/agent"
	"github.com/linuxsong/ambi/internal/platform"
)

type presentationProbe struct {
	occlusionFrameProbe
	onRequest  func()
	configured [][2]int
}

type scaledWindowProbe struct {
	presentationProbe
	pixels [2]int
}

func (p *scaledWindowProbe) BufferSize() (int, int) { return p.pixels[0], p.pixels[1] }

func TestWaylandScaleReconfiguresAndPaintsExactBuffer(t *testing.T) {
	var builds int
	v := newView(func(cx *Cx) Element {
		builds++
		measured := cx.MeasureText("Scale", TextStyle{})
		return Div().ID("root").Width(measured.Width).Height(measured.Height)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 494, Height: 130, verifyIncremental: true})
	defer h.Close()
	h.do(func() {
		p := &scaledWindowProbe{}
		p.onRequest = func() {}
		w := h.w
		w.plat, w.surface = p, p
		defer func() { w.plat, w.surface = nil, nil }()
		for _, tc := range []struct {
			scale         float32
			width, height int
		}{
			{1, 495, 130}, {2, 990, 260}, {1, 495, 130},
			// 495 * 124/120 is 511.5; float32 multiplication gives 511.49997.
			// The other axis (134.333...) rounds down, including screenshots.
			{124.0 / 120, 512, 134},
		} {
			p.pixels = [2]int{tc.width, tc.height}
			renders, layouts, previous := p.renders, w.layouts, builds
			scaleChanged := w.scale != tc.scale
			handler := (*platformHandler)(w)
			handler.Resized(495, 130, tc.scale)
			handler.Frame(platform.FrameInfo{})
			if len(p.configured) == 0 || p.configured[len(p.configured)-1] != p.pixels {
				t.Errorf("scale %g configured %v, want %v", tc.scale, p.configured, p.pixels)
			}
			scene := w.presented.scene
			if scene.Width != tc.width || scene.Height != tc.height || p.renders != renders+1 || w.layouts <= layouts ||
				scaleChanged && builds <= previous {
				t.Errorf("scale %g scene %dx%d, draws %d, layouts %d, measured builds %d",
					tc.scale, scene.Width, scene.Height, p.renders-renders, w.layouts-layouts, builds-previous)
			}
		}
	})
	noErrors(t, h)
}

func (p *presentationProbe) RequestFrame() { p.onRequest() }
func (*presentationProbe) Target() platform.SurfaceTarget {
	return platform.SurfaceTarget{Kind: platform.SurfaceWayland}
}
func (p *presentationProbe) Configure(width, height int) error {
	p.configured = append(p.configured, [2]int{width, height})
	return nil
}

func TestPresentationPermissionAgentFrame(t *testing.T) {
	for _, tc := range []struct {
		name      string
		suspended bool
		delay     time.Duration
	}{
		{"missing frame callback", false, 250 * time.Millisecond},
		{"suspended", true, time.Second / 60},
	} {
		t.Run(tc.name, func(t *testing.T) {
			count := 0
			h := NewHeadless(newView(func(*Cx) Element {
				return Button("count", fmt.Sprint(count)).OnClick(func(*Cx) { count++ })
			}), HeadlessOptions{ManualClock: true})
			defer h.Close()
			h.do(func() {
				w, p := h.w, &presentationProbe{}
				w.plat, w.surface = p, p
				defer func() { w.stopOcclusionRetries(); w.plat, w.surface = nil, nil }()
				handler := (*platformHandler)(w)
				p.covered = tc.suspended
				requested := false
				p.onRequest = func() {
					if requested {
						return
					}
					requested = true
					w.app.after(tc.delay, func() {
						requested, p.covered = false, true
						handler.Frame(platform.FrameInfo{ResetPrediction: true})
					})
				}
				peer := w.app.OpenWindow(WindowOptions{}, newView(func(cx *Cx) Element {
					cx.RequestAnimationFrame()
					return Text(cx.Now().String())
				})).rt
				visible := &occlusionFrameProbe{}
				peer.plat, peer.surface = visible, visible
				defer func() {
					peer.plat, peer.surface = nil, nil
					peer.closeRuntime()
				}()
				rev := w.semRev
				var reply agent.Response
				s := agentSession{app: w.app, hello: true, granted: Mutate, out: func(r agent.Response) { reply = r }}
				params, _ := json.Marshal(agent.ActParams{Target: "count", Op: agent.OpActivate, Rev: rev})
				s.handle(agent.Request{ID: 1, Method: "act", Params: params})
				advance := func(d time.Duration) {
					*w.app.clock = w.app.clock.Add(d)
					w.app.runTimers()
					(*platformHandler)(peer).Frame(platform.FrameInfo{})
				}
				advance(tc.delay - time.Nanosecond)
				if reply.ID != 0 || w.semRev != rev {
					t.Error("Agent action completed before its logical frame")
				}
				advance(time.Nanosecond)
				value := w.presented.sem.Find("count")
				if reply.ID != 1 || reply.Error != nil || w.semRev <= rev || value == nil || value.Label != "1" {
					t.Errorf("logical frame did not commit Agent action: reply=%+v rev=%d node=%+v", reply, w.semRev, value)
				}
				if !w.handle.Visible() || !w.visualStale || p.attempts != 0 || p.renders != 0 {
					t.Error("denying presentation changed visibility or entered the GPU")
				}
				if visible.renders != 2 || !peer.animating {
					t.Errorf("other window animation: %d renders, animating=%t", visible.renders, peer.animating)
				}
				handler.Resized(420, 260, 1.25)
				advance(tc.delay)
				if len(p.configured) != 0 || p.renders != 0 {
					t.Error("resize configured or rendered the occluded surface")
				}
				p.covered = false
				handler.Frame(platform.FrameInfo{})
				handler.Frame(platform.FrameInfo{})
				if w.visualStale || p.renders != 1 || len(p.configured) != 1 || p.configured[0] != [2]int{525, 325} {
					t.Errorf("recovery rendered %d times, configured %v, stale=%t", p.renders, p.configured, w.visualStale)
				}
			})
			noErrors(t, h)
		})
	}
}

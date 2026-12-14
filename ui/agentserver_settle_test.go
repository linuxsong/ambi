package ui

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/linuxsong/ambi/agent"
)

func TestAgentFailedFrameReplay(t *testing.T) {
	for _, mode := range []string{"build error", "render panic", "frozen tray"} {
		t.Run(mode, func(t *testing.T) {
			runs := 0
			failure := errors.New("deliberate frame failure")
			v := newView(func(*Cx) Element {
				if runs != 0 {
					if mode == "render panic" {
						panic(failure)
					}
					return Fail(failure)
				}
				return Button("run", "Run").OnClick(func(*Cx) { runs++ })
			})
			var h *Headless
			if mode == "frozen tray" {
				h = headless(t, emptyView())
				var tray *Tray
				var err error
				h.Run(func(a *App) {
					a.SetAgentHiddenWindowCapability(Mutate)
					tray, err = a.NewTray(TrayOptions{Icon: trayIcon(), Panel: &TrayPanelOptions{Root: v}})
				})
				must(t, err)
				must(t, h.OpenTrayPanel(0))
				h, err = h.TrayPanelWindow(0)
				must(t, err)
				h.Run(func(*App) { tray.ClosePanel() })
				if !h.w.frozenTrayPanel() {
					t.Fatal("expected frozen tray panel")
				}
			} else {
				h = headless(t, v)
			}
			noErrors(t, h)
			c := hello(t, h, agent.CapMutate)
			defer c.Close()
			w := h.w
			prev := w.presented
			p := agent.ActParams{Window: w.id, Rev: w.semRev, Target: "run", Op: agent.OpActivate, RequestID: "fail"}
			for range 2 {
				if res, err := c.Act(p); agent.ErrorCode(err) != agent.ErrFailed || res.OK {
					t.Errorf("failed frame returned %+v, %v", res, err)
				}
			}
			if errs := h.Errors(); len(errs) != 1 || !strings.Contains(errs[0].Error(), failure.Error()) {
				t.Fatalf("frame errors = %v", errs)
			}
			if runs != 1 || w.presented != prev || w.semRev != p.Rev || w.gen <= prev.gen {
				t.Fatalf("runs=%d, frame=%d -> %d, gen=%d, rev=%d -> %d", runs, prev.gen, w.presented.gen, w.gen, p.Rev, w.semRev)
			}
			// A later no-op must not inherit the failed generation.
			p.Op, p.RequestID = agent.OpScrollTo, "noop"
			if res, err := c.Act(p); err != nil || !res.OK || res.Rev != p.Rev {
				t.Fatalf("no-op after failure returned %+v, %v", res, err)
			}
		})
	}
}

func TestAgentDerivedCutoffSettlesAllWindows(t *testing.T) {
	var source Value[int]
	d := Derive(func(at ReadContext) int { return source.Get(at) / 10 })
	h := headless(t, emptyView())
	h.Run(func(a *App) {
		a.OpenWindow(WindowOptions{}, newView(func(cx *Cx) Element {
			return Text(fmt.Sprint(d.Get(cx))).ID("value")
		}))
	})
	other := h.Windows()[1].w
	h.do(func() {
		// Inspect synchronous completion before the headless pump adds
		// its own waiter sweep, which is absent on native platforms.
		out := map[int64]agent.Response{}
		s := &agentSession{app: h.app, granted: Mutate, hello: true, out: func(resp agent.Response) { out[resp.ID] = resp }}
		send := func(id int64, method string, params any) {
			raw, _ := json.Marshal(params)
			s.handle(agent.Request{ID: id, Method: method, Params: raw})
		}
		gen, rev, firstGen := other.gen, other.semRev, h.w.gen
		source.Set(1)
		send(1, "act", agent.ActParams{Window: other.id, Rev: rev, Target: "value", Op: agent.OpScrollTo})
		send(2, "wait", agent.WaitParams{Window: other.id, Idle: true})
		send(3, "wait", agent.WaitParams{Window: h.w.id, Stable: true})
		send(4, "wait", agent.WaitParams{Window: other.id, AfterRev: rev, Stable: true})
		if len(out) != 0 {
			t.Errorf("responses before stabilization: %+v", out)
		}
		h.w.produceFrame(true)
		if len(out) != 3 || out[1].ID != 1 || out[2].ID != 2 || out[3].ID != 3 {
			t.Errorf("responses after cutoff: %+v", out)
		}
		for _, resp := range out {
			if resp.Error != nil {
				t.Errorf("response %d: %v", resp.ID, resp.Error)
			}
		}
		if other.gen != gen || other.semRev != rev || h.w.gen != firstGen || other.needsFrame {
			t.Error("equal result scheduled a frame or changed the revision")
		}
		source.Set(10)
		h.w.produceFrame(true)
		if _, ok := out[4]; ok {
			t.Error("after_rev satisfied before the changed frame committed")
		}
		other.produceFrame(true)
		if resp, ok := out[4]; !ok || resp.Error != nil || other.semRev <= rev {
			t.Errorf("after_rev response: %+v, rev=%d", resp, other.semRev)
		}
	})
	noErrors(t, h)
}

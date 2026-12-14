package ui

import (
	"encoding/json"
	"testing"

	"github.com/linuxsong/ambi/agent"
)

func TestAgentRequestIDBindsPendingAndReplay(t *testing.T) {
	inspect := NewActionOf[json.RawMessage]("inspect.intent", Mutate)
	runs := 0
	h := headless(t, newView(func(*Cx) Element {
		return Div().ID("host").On(inspect.Handle(func(*Cx, json.RawMessage) error { runs++; return nil })).
			Child(Button("run", "Run").OnClick(func(*Cx) { runs++ }))
	}))
	out := map[int64]agent.Response{}
	s := &agentSession{app: h.app, hello: true, granted: Mutate, replay: newAgentReplayCache(maxAgentReplay),
		out: func(r agent.Response) { out[r.ID] = r }}
	send := func(id int64, method string, p any) {
		raw, err := json.Marshal(p)
		if err != nil {
			t.Error(err)
			return
		}
		s.handle(agent.Request{ID: id, Method: method, Params: raw})
	}
	original := agent.InvokeParams{Action: inspect.Name(), Target: "host", RequestID: "key",
		Arg: json.RawMessage(`{"a":9007199254740992,"b":[1,true]}`)}
	retry := original
	retry.Arg = json.RawMessage(`{ "b": [1,true], "\u0061": 9007199254740992 }`)
	conflicts := func(start int64) {
		for i, change := range []func(*agent.InvokeParams){
			func(p *agent.InvokeParams) { p.Target = "" },
			func(p *agent.InvokeParams) { p.Action = "other" },
			func(p *agent.InvokeParams) { p.Window = h.w.id },
			func(p *agent.InvokeParams) { p.Arg = json.RawMessage(`{"a":9007199254740993,"b":[1,true]}`) },
		} {
			p := original
			change(&p)
			send(start+int64(i), "invoke", p)
		}
		send(start+4, "act", agent.ActParams{Target: "host/run", Op: agent.OpActivate, Rev: h.w.semRev, RequestID: original.RequestID})
		for id := start; id < start+5; id++ {
			if e := out[id].Error; e == nil || e.Code != agent.ErrBadRequest {
				t.Errorf("conflicting request %d: %+v", id, out[id])
			}
		}
	}
	h.do(func() {
		send(1, "invoke", original)
		send(2, "invoke", retry)
		if len(out) != 0 {
			t.Errorf("matching retry did not wait: %+v", out)
		}
		conflicts(10)
	})
	h.do(func() {
		conflicts(20)
		send(3, "invoke", retry)
	})
	for _, id := range []int64{1, 2, 3} {
		if r := out[id]; r.ID != id || r.Error != nil || len(r.Result) == 0 || string(r.Result) != string(out[1].Result) {
			t.Fatalf("matching response %d: %+v", id, r)
		}
	}
	if runs != 1 {
		t.Fatalf("handler ran %d times", runs)
	}
	noErrors(t, h)
}

func TestAgentRequestIDActScopeAndValue(t *testing.T) {
	runs := 0
	view := newView(func(*Cx) Element {
		return Button("run", "Run").OnClick(func(*Cx) { runs++ })
	})
	h := headless(t, view)
	c, rev := agentHello(t, h, agent.CapMutate)
	p := agent.ActParams{Rev: rev, Target: "run", Op: agent.OpActivate, RequestID: "run"}
	_, err := c.Act(p)
	must(t, err)
	for _, change := range []func(*agent.ActParams){
		func(q *agent.ActParams) { q.Rev++ },
		func(q *agent.ActParams) { q.Op = agent.OpFocus },
		func(q *agent.ActParams) { q.Value = json.RawMessage("null") },
	} {
		q := p
		change(&q)
		_, err := c.Act(q)
		agentCode(t, err, agent.ErrBadRequest)
	}
	h.Run(func(a *App) { a.OpenWindow(WindowOptions{}, view) })
	h.Run(func(*App) { h.w.closeRuntime() })
	_, err = c.Act(p)
	agentCode(t, err, agent.ErrBadRequest)
	if runs != 1 {
		t.Fatalf("default window changed: runs=%d", runs)
	}
	noErrors(t, h)
}

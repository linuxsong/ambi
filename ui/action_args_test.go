package ui

import (
	"encoding/json"
	"errors"
	"reflect"
	"testing"

	"github.com/linuxsong/ambi/agent"
)

func TestActionOfAgentAndLocalArguments(t *testing.T) {
	inspect := NewActionOf[any]("inspect.value", Mutate)
	raw := NewActionOf[json.RawMessage]("inspect.raw", Mutate)
	var got []any
	h := headless(t, newView(func(*Cx) Element {
		return Div().ID("host")
	}))
	h.Run(func(a *App) {
		a.On(inspect.Handle(func(_ *Cx, v any) error { got = append(got, v); return nil }))
		a.On(raw.Handle(func(_ *Cx, v json.RawMessage) error { got = append(got, v); return nil }))
	})
	local := json.RawMessage(`{"local":true}`)
	must(t, h.Dispatch(inspect.With(local)))
	must(t, h.Dispatch(inspect.With(nil)))
	must(t, h.Dispatch(raw.With(local)))
	c := hello(t, h, agent.CapMutate)
	for _, arg := range []string{`{"v":[1,true]}`, `"text"`, "null"} {
		_, err := c.Invoke(agent.InvokeParams{Action: inspect.Name(), Arg: json.RawMessage(arg)})
		must(t, err)
	}
	for _, arg := range []string{`"text"`, "null"} {
		_, err := c.Invoke(agent.InvokeParams{Action: raw.Name(), Arg: json.RawMessage(arg)})
		must(t, err)
	}
	h.do(func() {
		s := &agentSession{app: h.app, hello: true, granted: Mutate}
		if e := s.invokeApp(agent.InvokeParams{Action: inspect.Name(), Arg: json.RawMessage("42")}); e != nil {
			t.Error(e)
		}
	})
	want := []any{local, nil, local, map[string]any{"v": []any{float64(1), true}}, "text", nil,
		json.RawMessage(`"text"`), json.RawMessage("null"), float64(42)}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("delivered %#v, want %#v", got, want)
	}
	noErrors(t, h)
}

func TestAgentInvokeArgumentBeforeDismiss(t *testing.T) {
	var trigger Ref
	action := NewActionOf[int]("options.set", Mutate)
	calls, dismisses := 0, 0
	h := headless(t, newView(func(*Cx) Element {
		return Column(
			Button("trigger", "Open").Ref(&trigger),
			Popover("pop").Trigger(&trigger).Label("Options").Content(Text("Open")).
				OnDismiss(func(*Cx) { dismisses++ }),
			Div().ID("host").On(action.Handle(func(*Cx, int) error { calls++; return nil })),
		)
	}))
	c := hello(t, h, agent.CapMutate)
	p := agent.InvokeParams{Target: "host", Action: action.Name(), Arg: json.RawMessage(`"bad"`)}
	_, err := c.Invoke(p)
	if agent.ErrorCode(err) != agent.ErrBadRequest || calls != 0 || dismisses != 0 {
		t.Fatalf("invalid invoke: err=%v calls=%d dismisses=%d", err, calls, dismisses)
	}
	p.Arg = json.RawMessage("1")
	_, err = c.Invoke(p)
	if err != nil || calls != 1 || dismisses != 1 {
		t.Fatalf("valid invoke: err=%v calls=%d dismisses=%d", err, calls, dismisses)
	}
	noErrors(t, h)
}

func TestActionNilDispatchAndHandlers(t *testing.T) {
	var zero ActionOf[int]
	plain := NewAction("nil.plain", Mutate)
	typed := NewActionOf[int]("nil.typed", Mutate)
	var errs []error
	h := headless(t, newView(func(*Cx) Element {
		return Div().On(plain.Handle(nil)).On(typed.Handle(nil)).Child(
			Button("run", "Run").OnClick(func(cx *Cx) {
				errs = append(errs, cx.Dispatch(nil), cx.Dispatch((*Action)(nil)), cx.Dispatch(plain), cx.Dispatch(typed.With(1)))
			}),
		)
	}))
	var reported []error
	h.Run(func(a *App) {
		a.OnError(func(err error) { reported = append(reported, err) })
		if err := a.BindKeys(Key("mod-k", zero.With(1))); err == nil || len(a.KeyBindings()) != 0 {
			t.Errorf("invalid key binding: %v", err)
		}
	})
	must(t, h.Click("run"))
	if len(errs) != 4 || len(reported) != 5 {
		t.Fatalf("dispatch errors=%v reported=%v", errs, reported)
	}
	for _, err := range errs {
		if err == nil || errors.Is(err, ErrInvalidInput) {
			t.Fatalf("unexpected dispatch error: %v", err)
		}
	}
}

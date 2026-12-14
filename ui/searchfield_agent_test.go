package ui

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/linuxsong/ambi/agent"
)

func TestSearchFieldAgent(t *testing.T) {
	value, plain, empty := "initial", "", ""
	var changes []string
	var submits int
	v := newView(func(*Cx) Element {
		return Div().Column().Child(
			Field("Find records", SearchField("query", value).Placeholder("Type a name").Suggestions([]string{"Mercury", "Mars"}).
				OnChange(func(_ *Cx, s string) { value = s; changes = append(changes, s) }).OnSubmit(func(*Cx) { submits++ })),
			SearchField("plain", plain).OnChange(func(_ *Cx, s string) { plain = s }),
			SearchField("empty", empty).OnChange(func(_ *Cx, s string) { empty = s }).Suggestions(nil),
			SearchField("ro", value).OnChange(func(_ *Cx, s string) { value = s }).ReadOnly(true).Suggestions([]string{"Mercury"}),
			SearchField("off", value).OnChange(func(_ *Cx, s string) { value = s }).Disabled(true).Suggestions([]string{"Mars"}),
		)
	})
	h := headless(t, v)
	h.Focus("query")
	must(t, h.Press("down"))
	interact := hello(t, h, agent.CapInteract)
	mutate := hello(t, h, agent.CapMutate)
	obs, err := mutate.Observe(agent.ObserveParams{})
	must(t, err)
	n := obs.Tree.Find("query")
	if n == nil || n.Role != "searchbox" || n.Value != "initial" || n.Label != "Find records" || n.Placeholder != "Type a name" ||
		!n.Focused || n.ReadOnly || n.Disabled || n.Expanded == nil || !*n.Expanded || !slices.Equal(n.Options, []string{"Mercury", "Mars"}) ||
		!slices.Contains(n.Actions, agent.OpSetValue) {
		t.Fatalf("query: %+v", n)
	}
	clear := obs.Tree.Find("query/clear")
	if clear == nil || clear.Role != "button" || clear.Label == "" || !slices.Contains(clear.Actions, agent.OpActivate) {
		t.Fatalf("clear: %+v", clear)
	}
	p, e := obs.Tree.Find("plain"), obs.Tree.Find("empty")
	if p == nil || e == nil || p.Options != nil || p.Expanded != nil || e.Options == nil || len(e.Options) != 0 || e.Expanded == nil || *e.Expanded {
		t.Fatalf("plain %+v, configured without results %+v", p, e)
	}
	for _, id := range []string{"ro", "off"} {
		n := obs.Tree.Find(id)
		if n == nil || n.ReadOnly != (id == "ro") || n.Disabled != (id == "off") || n.Expanded == nil || *n.Expanded ||
			len(n.Options) != 1 || slices.Contains(n.Actions, agent.OpSetValue) || obs.Tree.Find(id+"/clear") != nil {
			t.Fatalf("%s: %+v", id, n)
		}
	}
	set := func(c *agent.Client, id, s string) error {
		raw, err := json.Marshal(s)
		must(t, err)
		_, err = c.Act(agent.ActParams{Rev: h.Rev(), Target: id, Op: agent.OpSetValue, Value: raw})
		return err
	}
	activateClear := func(c *agent.Client) error {
		_, err := c.Act(agent.ActParams{Rev: h.Rev(), Target: "query/clear", Op: agent.OpActivate})
		return err
	}
	if agent.ErrorCode(set(interact, "query", "")) != agent.ErrDenied || agent.ErrorCode(activateClear(interact)) != agent.ErrDenied ||
		agent.ErrorCode(set(mutate, "ro", "new")) != agent.ErrBadRequest || agent.ErrorCode(set(mutate, "off", "")) != agent.ErrDisabled ||
		len(changes) != 0 || value != "initial" {
		t.Fatalf("unexpected mutation or capability result: value %q, changes %v", value, changes)
	}
	must(t, set(mutate, "query", "Mars"))
	if *h.Find("query").Expanded || h.Find("query/suggestions") != nil || value != "Mars" {
		t.Fatalf("setting a suggestion: %+v", h.Find("query"))
	}
	must(t, set(mutate, "query", ""))
	if value != "" || h.Find("query/clear") != nil {
		t.Fatalf("clearing with set_value: %+v", h.Find("query"))
	}
	must(t, set(mutate, "query", "Other"))
	must(t, activateClear(mutate))
	if value != "" || submits != 0 || !slices.Equal(changes, []string{"Mars", "", "Other", ""}) || h.Focused() != "query" {
		t.Fatalf("value %q, submits %d, changes %v, focus %q", value, submits, changes, h.Focused())
	}
}

func TestSearchFieldPrivateSuggestions(t *testing.T) {
	value := "private query"
	v := newView(func(*Cx) Element {
		return SearchField("query", value).OnChange(func(_ *Cx, s string) { value = s }).Private().Label("private label").Placeholder("private placeholder").
			Suggestions([]string{"private suggestion"})
	})
	h := headless(t, v)
	h.Run(func(a *App) { a.SetAgentCapability(Sensitive) })
	h.Focus("query")
	must(t, h.Press("down"))
	for _, cap := range []string{agent.CapRead, agent.CapMutate, agent.CapSensitive} {
		c := hello(t, h, cap)
		obs, err := c.Observe(agent.ObserveParams{})
		must(t, err)
		raw, err := json.Marshal(obs.Tree)
		must(t, err)
		query := obs.Tree.Find("query")
		row := obs.Tree.Find("query/suggestions/0")
		if query == nil || !query.Private || row == nil || !row.Private || query.Expanded == nil || !*query.Expanded {
			t.Fatalf("%s: private field %+v, private option %+v", cap, query, row)
		}
		for _, s := range []string{value, "private label", "private placeholder", "private suggestion"} {
			if strings.Contains(string(raw), s) != (cap == agent.CapSensitive) {
				t.Fatalf("%s: unexpected visibility of %q in %s", cap, s, raw)
			}
		}
	}
}

func TestSearchFieldAgentWaitForDebounce(t *testing.T) {
	var query, result string
	var updates []string
	release := make(chan struct{})
	v := newView(func(*Cx) Element {
		return Div().Column().Child(SearchField("query", query).OnChange(func(cx *Cx, s string) {
			query = s
			cx.Task("search", func(ctx context.Context) func(*Cx) {
				select {
				case <-time.After(10 * time.Millisecond):
				case <-ctx.Done():
					return nil
				}
				select {
				case <-release:
					return func(*Cx) { updates = append(updates, s); result = s }
				case <-ctx.Done():
					return nil
				}
			})
		}), Text(result).ID("result"))
	})
	h := headless(t, v)
	c := hello(t, h, agent.CapMutate)
	for _, text := range []string{`"previous"`, `"current"`} {
		_, err := c.Act(agent.ActParams{Rev: h.Rev(), Target: "query", Op: agent.OpSetValue, Value: json.RawMessage(text)})
		must(t, err)
	}
	obs, err := c.Observe(agent.ObserveParams{})
	must(t, err)
	if !obs.Busy || obs.Tasks != 1 {
		t.Fatalf("debounce not registered synchronously: busy %v, tasks %d", obs.Busy, obs.Tasks)
	}
	_, err = c.Wait(agent.WaitParams{Idle: true, TimeoutMS: 30})
	if agent.ErrorCode(err) != agent.ErrTimeout {
		t.Fatalf("wait during the request: %v", err)
	}
	close(release)
	_, err = c.Wait(agent.WaitParams{Idle: true, TimeoutMS: 5000})
	must(t, err)
	obs, err = c.Observe(agent.ObserveParams{})
	must(t, err)
	if obs.Busy || obs.Tree.Find("result").Label != "current" || !slices.Equal(updates, []string{"current"}) {
		t.Fatalf("after wait: result %q, updates %v, busy %v", result, updates, obs.Busy)
	}
}

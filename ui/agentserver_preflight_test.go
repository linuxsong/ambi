package ui

import (
	"encoding/json"
	"slices"
	"testing"

	"github.com/linuxsong/ambi/agent"
)

func TestAgentValuePreflightBeforeDismiss(t *testing.T) {
	var trigger Ref
	text := "keep"
	dismisses, changes := 0, 0
	h := headless(t, newView(func(*Cx) Element {
		return Column(
			Button("trigger", "Open").Ref(&trigger),
			Popover("pop").Trigger(&trigger).Label("Options").Content(Text("Open")).
				OnDismiss(func(*Cx) { dismisses++ }),
			TextField("text", text).OnChange(func(_ *Cx, v string) { text = v; changes++ }),
			NumberField("number", 3).OnChange(func(*Cx, float64) { changes++ }),
			Slider("slider", 3, 0, 10).OnChange(func(*Cx, float32) { changes++ }),
			SelectStrings("choice", []string{"A"}).SelectedKey("A").OnSelect(func(*Cx, string, string) { changes++ }),
		)
	}))
	h.Focus("trigger")
	c, rev := agentHello(t, h, agent.CapMutate)
	for _, tc := range []struct{ id, raw string }{
		{"text", ""}, {"text", "null"}, {"text", "123"},
		{"number", `"oops"`}, {"slider", `"NaN"`}, {"slider", `"+Inf"`}, {"choice", `"B"`},
	} {
		var value json.RawMessage
		if tc.raw != "" {
			value = json.RawMessage(tc.raw)
		}
		_, err := c.Act(agent.ActParams{Rev: rev, Target: tc.id, Op: agent.OpSetValue, Value: value})
		if agent.ErrorCode(err) != agent.ErrBadRequest || text != "keep" || changes != 0 || dismisses != 0 || !h.Find("trigger").Focused {
			t.Fatalf("%s set_value %s: err=%v text=%q changes=%d dismisses=%d focus=%v", tc.id, tc.raw, err, text, changes, dismisses, h.Find("trigger").Focused)
		}
	}
	_, err := c.Act(agent.ActParams{Rev: rev, Target: "text", Op: agent.OpSetValue, Value: json.RawMessage(`""`)})
	if err != nil || text != "" || changes != 1 || dismisses != 1 {
		t.Fatalf("explicit clear: err=%v text=%q changes=%d dismisses=%d", err, text, changes, dismisses)
	}
	noErrors(t, h)
}

func TestAgentCompositeButtonPreflight(t *testing.T) {
	privileged := NewAction("button.privileged", Sensitive)
	ordinary := NewAction("button.ordinary", Interact)
	clicks, toggles, calls := 0, 0, 0
	h := headless(t, newView(func(*Cx) Element {
		run := func(*Cx) error { calls++; return nil }
		return Div().Column().On(privileged.Handle(run)).On(ordinary.Handle(run)).Child(
			Button("click", "Click").OnClick(func(*Cx) { clicks++ }).Action(privileged),
			Button("toggle", "Toggle").Checked(false).OnToggle(func(*Cx, bool) { toggles++ }).Action(privileged),
			Button("ordinary", "Ordinary").OnClick(func(*Cx) { clicks++ }).Action(ordinary),
			Button("only", "Only").Action(ordinary),
		)
	}))
	h.Run(func(a *App) { a.SetAgentCapability(Sensitive) })
	mutate, rev := agentHello(t, h, agent.CapMutate)
	interact := hello(t, h, agent.CapInteract)
	for _, tc := range []struct {
		c      *agent.Client
		id, op string
	}{{mutate, "click", agent.OpActivate}, {mutate, "toggle", agent.OpToggle}, {interact, "ordinary", agent.OpActivate}} {
		_, err := tc.c.Act(agent.ActParams{Rev: rev, Target: tc.id, Op: tc.op})
		if agent.ErrorCode(err) != agent.ErrDenied || clicks+toggles+calls != 0 {
			t.Fatalf("%s: err=%v clicks=%d toggles=%d calls=%d", tc.id, err, clicks, toggles, calls)
		}
	}
	_, err := interact.Act(agent.ActParams{Rev: rev, Target: "only", Op: agent.OpActivate})
	must(t, err)
	sensitive := hello(t, h, agent.CapSensitive)
	for _, id := range []string{"click", "toggle"} {
		_, err := sensitive.Act(agent.ActParams{Rev: h.Rev(), Target: id, Op: agent.OpActivate})
		must(t, err)
	}
	if clicks != 1 || toggles != 1 || calls != 3 {
		t.Fatalf("clicks=%d toggles=%d calls=%d", clicks, toggles, calls)
	}
	noErrors(t, h)
}

func TestAgentSelectNoOpKeepsPopover(t *testing.T) {
	var trigger Ref
	var sel Selection
	sel.Set("a")
	dismisses, changes := 0, 0
	h := headless(t, newView(func(*Cx) Element {
		model := Slice([]string{"a", "b"}, func(v string) string { return v })
		row := func(_ *Cx, v string, _ int) Element { return Text(v) }
		return Column(
			Button("trigger", "Open").Ref(&trigger),
			Popover("pop").Trigger(&trigger).Label("Options").Content(Text("Open")).
				OnDismiss(func(*Cx) { dismisses++ }),
			List("single", model, row).Selected(0).OnSelect(func(*Cx, int) { changes++ }).Height(80),
			List("multi", model, row).Selection(&sel).OnSelectionChange(func(*Cx) { changes++ }).Height(80),
		)
	}))
	c, rev := agentHello(t, h, agent.CapInteract)
	before, err := c.Observe(agent.ObserveParams{})
	must(t, err)
	for _, tc := range []struct{ id, op string }{{"single/a", agent.OpSelect}, {"multi/a", agent.OpSelect}, {"multi/b", agent.OpDeselect}} {
		_, err := c.Act(agent.ActParams{Rev: rev, Target: tc.id, Op: tc.op})
		must(t, err)
	}
	after, err := c.Observe(agent.ObserveParams{})
	must(t, err)
	if changes != 0 || dismisses != 0 || before.Frame != after.Frame {
		t.Fatalf("no-op selection: changes=%d dismisses=%d frame=%d -> %d", changes, dismisses, before.Frame, after.Frame)
	}
	_, err = c.Act(agent.ActParams{Rev: rev, Target: "multi/b", Op: agent.OpSelect})
	if err != nil || changes != 1 || dismisses != 1 || !sel.Has("b") {
		t.Fatalf("selection: err=%v changes=%d dismisses=%d", err, changes, dismisses)
	}
	noErrors(t, h)
}

func TestAgentSelectAfterDismiss(t *testing.T) {
	for _, tc := range []struct {
		kind, op, dismiss string
		wantChanges       int
		wantKeys          []string
	}{
		{"list", agent.OpSelect, "remove", 0, nil},
		{"list", agent.OpSelect, "swap", 1, []string{"b"}},
		{"list", agent.OpSelect, "close", 0, nil},
		{"grid", agent.OpSelect, "remove", 0, nil},
		{"grid", agent.OpSelect, "swap", 1, []string{"b"}},
		{"table", agent.OpDeselect, "remove", 0, []string{"a", "b"}},
		{"table", agent.OpDeselect, "swap", 1, []string{"a"}},
		{"tree", agent.OpSelect, "close", 0, nil},
		{"tree", agent.OpSelect, "select-in-dismiss", 0, []string{"b"}},
	} {
		t.Run(tc.kind+"/"+tc.op+"/"+tc.dismiss, func(t *testing.T) {
			key := func(s string) string { return s }
			model := NewModel(key, "a", "b")
			single := -1
			var sel Selection
			if tc.op == agent.OpDeselect {
				sel.Set("a", "b")
			}
			var trigger Ref
			dismisses, changes := 0, 0
			dismiss := func(cx *Cx) {
				dismisses++
				switch tc.dismiss {
				case "remove":
					model.RemoveByKey("b")
				case "swap":
					model.Swap(0, 1)
				case "close":
					cx.Window().Close()
				case "select-in-dismiss":
					sel.Set("b")
				}
			}
			change := func(*Cx) { changes++ }
			h := headless(t, newView(func(*Cx) Element {
				row := func(_ *Cx, s string, _ int) Element { return Text(s) }
				var items Element
				switch tc.kind {
				case "list":
					items = List("items", model, row).Height(120).Selected(single).OnSelect(func(cx *Cx, i int) {
						single = i
						sel.Set(model.Key(i))
						change(cx)
					})
				case "grid":
					items = GridView("items", model, row).Height(120).Selection(&sel).OnSelectionChange(change)
				case "table":
					items = Table("items", model, TextCol("name", "Name", key)).Height(120).Selection(&sel).OnSelectionChange(change)
				case "tree":
					tree := TreeOf([]string{"a", "b"}, key, func(string) []string { return nil })
					items = Tree("items", tree, func(_ *Cx, s string) Element { return Text(s) }).
						Height(120).Selection(&sel).OnSelectionChange(change)
				}
				return Column(
					Button("trigger", "Open").Ref(&trigger),
					Popover("pop").Trigger(&trigger).Label("Options").Content(Text("Open")).OnDismiss(dismiss),
					items,
				)
			}))
			h.Run(func(a *App) { a.SetQuitOnLastWindowClosed(false) })
			target := "items/b"
			if tc.kind == "table" {
				target = "items/rows/b"
			}
			c, rev := agentHello(t, h, agent.CapInteract)
			_, err := c.Act(agent.ActParams{Rev: rev, Target: target, Op: tc.op})
			if tc.dismiss == "remove" || tc.dismiss == "close" {
				if agent.ErrorCode(err) != agent.ErrNotFound {
					t.Fatalf("err=%v, want ErrNotFound", err)
				}
			} else {
				must(t, err)
				if row := h.Find(target); row == nil || row.Selected != (tc.op == agent.OpSelect) {
					t.Fatalf("unexpected row after %s: %+v", tc.op, row)
				}
			}
			if dismisses != 1 || changes != tc.wantChanges || !slices.Equal(sel.Keys(), tc.wantKeys) {
				t.Fatalf("dismisses=%d changes=%d selected=%v, want 1, %d, %v", dismisses, changes, sel.Keys(), tc.wantChanges, tc.wantKeys)
			}
			noErrors(t, h)
		})
	}
}

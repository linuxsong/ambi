package ui

import (
	"fmt"
	"strings"
	"testing"
)

type observedTestView struct {
	Observed
	*viewFunc
}

func TestObservedHandlers(t *testing.T) {
	calls := 0
	var handle *Handle
	v := &observedTestView{viewFunc: newView(func(cx *Cx) Element {
		handle = cx.Handle()
		return Div().Column().Child(
			Button("run", "Run").OnClick(func(*Cx) { calls++ }),
			Button("notify", "Notify").OnClick(func(cx *Cx) { cx.Notify() }),
		)
	})}
	h := headless(t, v)
	before := h.Renders()
	must(t, h.Click("run"))
	handleForUpdates := handle
	handleForUpdates.Update(func(*Cx) { calls++ })
	handleForUpdates.Go(func() func(*Cx) { return func(*Cx) { calls++ } })
	h.Settle()
	if calls != 3 || h.Renders() != before {
		t.Fatalf("callbacks %d, renders %d -> %d", calls, before, h.Renders())
	}
	must(t, h.Click("notify"))
	if got := h.Renders(); got != before+1 {
		t.Fatalf("explicit Notify: renders %d, want %d", got, before+1)
	}
	noErrors(t, h)
}

func TestObservedVerifyMissingNotify(t *testing.T) {
	count := 0
	var handle *Handle
	v := &observedTestView{viewFunc: newView(func(cx *Cx) Element {
		handle = cx.Handle()
		return Text(fmt.Sprint(count)).ID("count")
	})}
	h := NewHeadless(v, HeadlessOptions{verifyNotify: true})
	defer h.Close()
	handle.Update(func(*Cx) { count++ })
	h.Settle()
	errs := notifyErrors(h)
	if len(errs) != 1 || !strings.Contains(errs[0], "without Notify") || !strings.Contains(errs[0], `at "count"`) {
		t.Fatalf("missing plain-field notification: got %q", errs)
	}
}

func TestObservedControlState(t *testing.T) {
	var value Value[string]
	options := []string{"One", "Two"}
	v := &observedTestView{viewFunc: newView(func(*Cx) Element {
		return Div().Column().Child(
			SelectStrings("choice", options).SelectedKey(options[0]),
			TextField("field", "").Bind(&value),
			NumberField("number", 5),
		)
	})}
	h := headless(t, v)
	before := h.Renders()
	must(t, h.Click("choice"))
	opts := h.Find("choice/options")
	if opts == nil || len(opts.Children) < 2 {
		t.Fatal("select did not open")
	}
	opt1ID := opts.Children[1].ID
	must(t, h.Click(opt1ID))
	if h.Find(opt1ID) != nil {
		t.Fatal("select did not close")
	}
	if h.Renders() != before {
		t.Fatalf("select opening and closing re-rendered its owner")
	}
	h.Focus("field")
	h.Type("edit")
	if n := h.Find("field"); n == nil || n.Value != "edit" || value.value != "edit" {
		t.Fatalf("text input: model %q, semantics %+v", value.value, n)
	}
	h.Focus("number")
	must(t, h.Press("mod-a"))
	h.Type("invalid")
	must(t, h.Press("enter"))
	if n := h.Find("number"); n == nil || n.Value != "5" {
		t.Fatalf("invalid number did not revert: %+v", n)
	}
	if got := h.Renders(); got != before {
		t.Fatalf("field controls re-rendered owner: %d -> %d", before, got)
	}
	noErrors(t, h)
}

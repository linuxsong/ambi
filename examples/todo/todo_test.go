package main

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/linuxsong/ambi/agent"
	"github.com/linuxsong/ambi/ui"
)

func open(t *testing.T, path string) (*Todos, *ui.Headless) {
	t.Helper()
	todos, err := NewTodos(path)
	if err != nil {
		t.Fatal(err)
	}
	w := ui.NewHeadless(todos, ui.HeadlessOptions{Width: 560, Height: 640})
	t.Cleanup(w.Close)
	return todos, w
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func titles(w *ui.Headless) []string {
	var out []string
	list := w.Find("todo/items")
	list.Walk(func(n *ui.SemNode) {
		if n.Role == "checkbox" && n.ID != "" {
			out = append(out, n.Label)
		}
	})
	return out
}

func label(w *ui.Headless, id string) string {
	if n := w.Find(id); n != nil {
		return n.Label
	}
	return "<missing " + id + ">"
}

func TestTodoEndToEnd(t *testing.T) {
	path := filepath.Join(t.TempDir(), "todos.json")
	todos, w := open(t, path)

	// Add with the keyboard.
	must(t, w.Click("todo/new"))
	if w.Focused() != "todo/new" {
		t.Fatalf("focus = %q", w.Focused())
	}
	w.Type("Buy")
	must(t, w.Press("space")) // a space key must type, not submit
	w.Type("milk")
	must(t, w.Press("enter"))
	// Add with the button.
	w.Type("Write report")
	must(t, w.Click("todo/add"))
	w.Type("Call mom")
	must(t, w.Press("enter"))
	if got := strings.Join(titles(w), "|"); got != "Buy milk|Write report|Call mom" {
		t.Fatalf("titles = %q", got)
	}
	if todos.draft != "" || w.Find("todo/new").Value != "" {
		t.Fatalf("draft not cleared: %q", todos.draft)
	}
	if got := label(w, "todo/count"); got != "3 items left" {
		t.Fatalf("count = %q", got)
	}
	if n := w.Find("todo/add"); !n.Disabled {
		t.Fatal("add button should be disabled for an empty draft")
	}

	// Toggle by clicking the checkbox.
	must(t, w.Click("todo/items/1/done"))
	if n := w.Find("todo/items/1/done"); n.Checked == nil || !*n.Checked {
		t.Fatalf("item 1 not checked: %+v", n)
	}
	if got := label(w, "todo/count"); got != "2 items left" {
		t.Fatalf("count = %q", got)
	}

	// Filters.
	must(t, w.Click("todo/filter/active"))
	if got := strings.Join(titles(w), "|"); got != "Write report|Call mom" {
		t.Fatalf("active = %q", got)
	}
	must(t, w.Click("todo/filter/completed"))
	if got := strings.Join(titles(w), "|"); got != "Buy milk" {
		t.Fatalf("completed = %q", got)
	}
	must(t, w.Click("todo/filter/all"))

	// Edit inline.
	must(t, w.Click("todo/items/2/edit"))
	if w.Focused() != "todo/items/2/title-field" {
		t.Fatalf("focus after edit = %q", w.Focused())
	}
	must(t, w.Press("mod-a"))
	w.Type("Write the report")
	must(t, w.Press("enter"))
	if got := strings.Join(titles(w), "|"); got != "Buy milk|Write the report|Call mom" {
		t.Fatalf("after edit = %q", got)
	}

	// Delete and clear completed.
	must(t, w.Click("todo/items/3/remove"))
	must(t, w.Click("todo/clear"))
	if w.Focused() != "todo/confirm/cancel" {
		t.Fatalf("dialog focus = %q", w.Focused())
	}
	must(t, w.Press("escape"))
	if w.Find("todo/confirm") != nil {
		t.Fatal("escape should close the dialog")
	}
	must(t, w.Click("todo/clear"))
	must(t, w.Click("todo/confirm/delete"))
	if got := strings.Join(titles(w), "|"); got != "Write the report" {
		t.Fatalf("after delete/clear = %q", got)
	}

	// Mark all, then reload from disk.
	must(t, w.Click("todo/all"))
	if got := label(w, "todo/count"); got != "0 items left" {
		t.Fatalf("count = %q", got)
	}
	if errs := w.Errors(); len(errs) > 0 {
		t.Fatal(errs)
	}
	again, err := NewTodos(path)
	must(t, err)
	if len(again.items) != 1 || again.items[0].Title != "Write the report" || !again.items[0].Done {
		t.Fatalf("reloaded = %+v", again.items)
	}
}

func TestTodoKeyboardOnly(t *testing.T) {
	todos, w := open(t, "")
	w.Run(func(app *ui.App) { must(t, todos.setMenus(app)) })
	clearShortcutAvailable := func(want bool) {
		t.Helper()
		w.Run(func(app *ui.App) {
			if got := slices.ContainsFunc(app.KeyBindings(), func(u ui.KeyUse) bool {
				return u.Menu == "Tasks > Clear Completed…"
			}); got != want {
				t.Errorf("Clear Completed shortcut available = %v, want %v", got, want)
			}
		})
	}
	clearShortcutAvailable(false)
	must(t, w.Press("mod-n"))
	if w.Focused() != "todo/new" {
		t.Fatalf("focus = %q", w.Focused())
	}
	w.Type("First")
	must(t, w.Press("enter"))
	// Tab from the field: add button is disabled (skipped), list row controls follow.
	must(t, w.Press("tab"))
	if w.Focused() != "todo/items/1/done" {
		t.Fatalf("focus after tab = %q", w.Focused())
	}
	must(t, w.Press("space"))
	if n := w.Find("todo/items/1/done"); n.Checked == nil || !*n.Checked {
		t.Fatal("space did not toggle")
	}
	clearShortcutAvailable(true)
	must(t, w.Press("shift-tab"))
	if w.Focused() != "todo/new" {
		t.Fatalf("focus after shift-tab = %q", w.Focused())
	}
	must(t, w.Press("mod-2"))
	if got := titles(w); len(got) != 0 {
		t.Fatalf("Active shortcut shows completed tasks: %v", got)
	}
	must(t, w.Press("mod-3"))
	if got := strings.Join(titles(w), "|"); got != "First" {
		t.Fatalf("Completed shortcut shows %q", got)
	}
	must(t, w.Press("mod-shift-backspace"))
	if !todos.confirm {
		t.Fatal("Clear Completed shortcut did not open confirmation")
	}
	must(t, w.Dispatch(ClearComplete))
	clearShortcutAvailable(false)
}

func TestTodoFilteredEdit(t *testing.T) {
	todos, err := NewTodos("")
	must(t, err)
	for id := 1; id <= 120; id++ {
		todos.items = append(todos.items, Item{ID: id, Title: fmt.Sprint(id), Done: id%2 == 0})
	}
	w := ui.NewHeadless(todos, ui.HeadlessOptions{Width: 560, Height: 640})
	t.Cleanup(w.Close)
	c := w.Agent()
	filter := agent.InvokeParams{Action: "todo.filter", Arg: json.RawMessage(`"active"`)}
	_, err = c.Hello(agent.HelloParams{Client: "test"})
	must(t, err)
	if _, err = c.Invoke(filter); agent.ErrorCode(err) != agent.ErrDenied || todos.filter != FilterAll {
		t.Fatalf("read-only filter: %q, %v", todos.filter, err)
	}
	_, err = c.Hello(agent.HelloParams{Client: "test", Capabilities: []string{agent.CapInteract}})
	must(t, err)
	_, err = c.Invoke(filter)
	must(t, err)
	if todos.filter != FilterActive || w.Find("todo/items/61/edit") != nil {
		t.Fatal("expected an active task outside the viewport")
	}
	_, err = c.Invoke(agent.InvokeParams{Action: "todo.edit", Arg: json.RawMessage("61")})
	must(t, err)
	if got := w.Focused(); got != "todo/items/61/title-field" {
		t.Fatalf("focus after revealing filtered row = %q", got)
	}
	_, err = c.Invoke(agent.InvokeParams{Action: "todo.edit", Arg: json.RawMessage("62")})
	if agent.ErrorCode(err) != agent.ErrFailed || !strings.Contains(err.Error(), "hidden") {
		t.Fatalf("expected hidden task rejection, got %v", err)
	}
	if todos.editing != 61 || todos.editText != "61" || w.Focused() != "todo/items/61/title-field" {
		t.Fatal("hidden task displaced the current edit")
	}
	if errs := w.Errors(); len(errs) != 0 {
		t.Fatal(errs)
	}
}

func TestTodoAgent(t *testing.T) {
	_, w := open(t, "")
	c := w.Agent()

	// Calls before hello are denied; after a default hello, sessions are read-only.
	if _, err := c.Observe(agent.ObserveParams{}); agent.ErrorCode(err) != agent.ErrDenied {
		t.Fatalf("expected denied before hello, got %v", err)
	}
	if _, err := c.Hello(agent.HelloParams{Client: "test"}); err != nil {
		t.Fatal(err)
	}
	obs, err := c.Observe(agent.ObserveParams{})
	must(t, err)
	_, err = c.Act(agent.ActParams{Rev: obs.Rev, Target: "todo/new", Op: agent.OpSetValue, Value: json.RawMessage(`"x"`)})
	if agent.ErrorCode(err) != agent.ErrDenied {
		t.Fatalf("expected denied with read capability, got %v", err)
	}
	hello, err := c.Hello(agent.HelloParams{Client: "test", Capabilities: []string{agent.CapMutate}})
	must(t, err)
	if hello.Protocol != agent.Protocol || hello.Granted[len(hello.Granted)-1] != agent.CapMutate {
		t.Fatalf("hello = %+v", hello)
	}

	obs, err = c.Observe(agent.ObserveParams{})
	must(t, err)
	res, err := c.Act(agent.ActParams{Rev: obs.Rev, Target: "todo/new", Op: agent.OpSetValue, Value: json.RawMessage(`"Agent task"`), RequestID: "r1"})
	must(t, err)
	if _, err := c.Invoke(agent.InvokeParams{Action: "todo.add", Target: "todo/new", RequestID: "r2"}); err != nil {
		t.Fatal(err)
	}
	// Replaying r2 must not add a second item.
	if _, err := c.Invoke(agent.InvokeParams{Action: "todo.add", Target: "todo/new", RequestID: "r2"}); err != nil {
		t.Fatal(err)
	}
	obs, err = c.Observe(agent.ObserveParams{})
	must(t, err)
	if obs.Rev <= res.Rev {
		t.Fatalf("rev did not advance: %d <= %d", obs.Rev, res.Rev)
	}
	if got := strings.Join(titles(w), "|"); got != "Agent task" {
		t.Fatalf("titles = %q", got)
	}
	// A stale rev is rejected.
	_, err = c.Act(agent.ActParams{Rev: res.Rev, Target: "todo/items/1/done", Op: agent.OpActivate})
	if agent.ErrorCode(err) != agent.ErrStale {
		t.Fatalf("expected stale, got %v", err)
	}
	// Typed action argument via invoke.
	if _, err := c.Invoke(agent.InvokeParams{Action: "todo.toggle", Arg: json.RawMessage(`1`)}); err != nil {
		t.Fatal(err)
	}
	if n := w.Find("todo/items/1/done"); n.Checked == nil || !*n.Checked {
		t.Fatal("invoke toggle failed")
	}
	// Handler errors are reported.
	_, err = c.Invoke(agent.InvokeParams{Action: "todo.toggle", Arg: json.RawMessage(`99`)})
	if agent.ErrorCode(err) != agent.ErrFailed {
		t.Fatalf("expected failed, got %v", err)
	}
	// Activate with the current rev.
	obs, err = c.Observe(agent.ObserveParams{})
	must(t, err)
	if _, err := c.Act(agent.ActParams{Rev: obs.Rev, Target: "todo/items/1/remove", Op: agent.OpActivate}); err != nil {
		t.Fatal(err)
	}
	if w.Find("todo/items") != nil {
		t.Fatal("list should be gone after removing the only item")
	}
	// Wait returns once idle.
	if _, err := c.Wait(agent.WaitParams{Idle: true, TimeoutMS: 1000}); err != nil {
		t.Fatal(err)
	}
}

// Rows animate in and out without affecting what tests and Agents see.
func TestTodoRowsAnimate(t *testing.T) {
	todos, err := NewTodos(filepath.Join(t.TempDir(), "todos.json"))
	if err != nil {
		t.Fatal(err)
	}
	w := ui.NewHeadless(todos, ui.HeadlessOptions{Width: 560, Height: 640, ManualClock: true})
	t.Cleanup(w.Close)
	for _, s := range []string{"One", "Two"} {
		must(t, w.Click("todo/new"))
		w.Type(s)
		must(t, w.Press("enter"))
	}
	if !w.Animating() {
		t.Fatal("an added row should animate in")
	}
	w.Advance(time.Second)
	if w.Animating() {
		t.Fatal("still animating after the enter")
	}
	first := todos.items[0].ID
	must(t, w.Click(fmt.Sprintf("todo/items/%d/remove", first)))
	if got := titles(w); len(got) != 1 || got[0] != "Two" {
		t.Fatalf("titles right after delete = %v", got)
	}
	if !w.Animating() {
		t.Fatal("deleted row should fade out and the other glide up")
	}
	rev := w.Rev()
	w.Advance(time.Second)
	if w.Animating() || w.Rev() != rev {
		t.Fatalf("animating=%v rev %d -> %d", w.Animating(), rev, w.Rev())
	}
}

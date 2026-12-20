package main

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/linuxsong/ambi/agent"
	"github.com/linuxsong/ambi/ui"
)

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func open(t *testing.T, path string) (*Budget, *ui.Headless) {
	t.Helper()
	b, err := NewBudget(path)
	must(t, err)
	b.now = func() time.Time { return time.Date(2026, 11, 10, 9, 0, 0, 0, time.UTC) }
	b.resetForm()
	w := ui.NewHeadless(b, ui.HeadlessOptions{Width: 900, Height: 640})
	t.Cleanup(w.Close)
	w.Run(setup)
	return b, w
}

// rows returns the labels of the visible list rows, top to bottom.
func rows(w *ui.Headless) []string {
	var out []string
	if l := w.Find("budget/list"); l != nil {
		l.Walk(func(n *ui.SemNode) {
			if strings.HasSuffix(n.ID, "/row") {
				out = append(out, n.Label)
			}
		})
	}
	return out
}

func label(w *ui.Headless, id string) string {
	if n := w.Find(id); n != nil {
		return n.Label
	}
	return "<missing " + id + ">"
}

// addExpense fills the add form with the keyboard and submits with Enter.
func addExpense(t *testing.T, w *ui.Headless, amount string, cat int, note, date string) {
	t.Helper()
	must(t, w.Press("mod-n"))
	w.Type(amount)
	if cat > 0 {
		must(t, w.Click("budget/form/category"))
		opts := w.Find("budget/form/category/options")
		if opts == nil || cat >= len(opts.Children) {
			t.Fatalf("category options missing for index %d: %+v", cat, opts)
		}
		must(t, w.Click(opts.Children[cat].ID))
	}
	if date != "" {
		must(t, w.Click("budget/form/date"))
		must(t, w.Press("mod-a"))
		w.Type(date)
	}
	must(t, w.Click("budget/form/note"))
	w.Type(note)
	must(t, w.Press("enter"))
}

func TestParseAmount(t *testing.T) {
	for in, want := range map[string]int64{"12": 1200, "12.5": 1250, "0.01": 1, " 3.40 ": 340} {
		if got, err := ParseAmount(in); err != nil || got != want {
			t.Errorf("ParseAmount(%q) = %d, %v", in, got, err)
		}
	}
	for _, in := range []string{"", "0", "0.00", "-1", "1.234", "abc", "1e3", ".5", "1,000"} {
		if _, err := ParseAmount(in); err == nil {
			t.Errorf("ParseAmount(%q) accepted", in)
		}
	}
	if got := Money(123456789); got != "$1,234,567.89" {
		t.Errorf("Money = %q", got)
	}
}

func TestAddValidAndInvalid(t *testing.T) {
	b, w := open(t, "")
	if w.Find("budget/empty") == nil {
		t.Fatal("empty state missing")
	}
	if v := w.Find("budget/form/date").Value; v != "2026-11-10" {
		t.Fatalf("default date = %q", v)
	}
	// Invalid amount: inline error, nothing stored.
	addExpense(t, w, "12.345", 0, "lunch", "")
	if got := label(w, "budget/form/error"); !strings.Contains(got, "up to 2 decimals") {
		t.Fatalf("error = %q", got)
	}
	if len(b.store.Items) != 0 {
		t.Fatal("invalid expense stored")
	}
	// Invalid date.
	must(t, w.Click("budget/form/amount"))
	must(t, w.Press("mod-a"))
	w.Type("12.34")
	must(t, w.Click("budget/form/date"))
	must(t, w.Press("mod-a"))
	w.Type("2026-13-01")
	must(t, w.Press("enter"))
	if got := label(w, "budget/form/error"); !strings.Contains(got, "YYYY-MM-DD") {
		t.Fatalf("date error = %q", got)
	}
	// Fix it and submit with the button.
	must(t, w.Press("mod-a"))
	w.Type("2026-11-09")
	must(t, w.Click("budget/form/submit"))
	if w.Find("budget/form/error") != nil {
		t.Fatal("error should clear after a valid submit")
	}
	if got := strings.Join(rows(w), "|"); got != "2026-11-09 Food $12.34 lunch" {
		t.Fatalf("rows = %q", got)
	}
	if w.Find("budget/form/amount").Value != "" || w.Find("budget/form/date").Value != "2026-11-10" {
		t.Fatal("form not reset")
	}
	if w.Focused() != "budget/form/amount" {
		t.Fatalf("focus = %q", w.Focused())
	}
	// Newest first; category via the Select.
	addExpense(t, w, "40", 1, "Taxi home", "")
	if got := strings.Join(rows(w), "|"); got != "2026-11-10 Transport $40.00 Taxi home|2026-11-09 Food $12.34 lunch" {
		t.Fatalf("rows = %q", got)
	}
	if got := label(w, "budget/summary/total"); got != "$52.34" {
		t.Fatalf("total = %q", got)
	}
	// Validation failures are shown in the form, not reported as errors.
	if errs := w.Errors(); len(errs) != 0 {
		t.Fatalf("errors = %v", errs)
	}
}

func TestFilterAndSearch(t *testing.T) {
	_, w := open(t, "")
	addExpense(t, w, "10", 0, "Groceries", "2026-11-01")
	addExpense(t, w, "5.50", 0, "Coffee beans", "2026-11-02")
	addExpense(t, w, "2.75", 1, "Bus", "2026-11-03")
	if got := label(w, "budget/summary/total"); got != "$18.25" {
		t.Fatalf("total = %q", got)
	}
	if label(w, "budget/summary/cat-Food") != "$15.50" || label(w, "budget/summary/cat-Transport") != "$2.75" {
		t.Fatal("breakdown wrong")
	}
	// Category filter.
	must(t, w.Click("budget/filter"))
	filterOpts := w.Find("budget/filter/options")
	if filterOpts == nil || len(filterOpts.Children) < 2 {
		t.Fatalf("filter options missing: %+v", filterOpts)
	}
	must(t, w.Click(filterOpts.Children[1].ID)) // Food
	if got := strings.Join(rows(w), "|"); got != "2026-11-02 Food $5.50 Coffee beans|2026-11-01 Food $10.00 Groceries" {
		t.Fatalf("food rows = %q", got)
	}
	if got := label(w, "budget/summary/total"); got != "$15.50" {
		t.Fatalf("filtered total = %q", got)
	}
	if w.Find("budget/summary/cat-Transport") != nil {
		t.Fatal("transport should not be in the filtered breakdown")
	}
	// Search (case-insensitive) within the filter.
	must(t, w.Press("mod-f"))
	if w.Focused() != "budget/search" {
		t.Fatalf("focus = %q", w.Focused())
	}
	w.Type("COFFEE")
	if got := strings.Join(rows(w), "|"); got != "2026-11-02 Food $5.50 Coffee beans" {
		t.Fatalf("search rows = %q", got)
	}
	w.Type("x")
	if w.Find("budget/empty") == nil || label(w, "budget/summary/total") != "$0.00" {
		t.Fatal("expected no matches")
	}
	must(t, w.Press("mod-a"))
	must(t, w.Press("backspace"))
	// Menu shortcut resets the filter.
	must(t, w.Press("mod-0"))
	if n := len(rows(w)); n != 3 || w.Find("budget/filter").Value != "All" {
		t.Fatalf("rows = %d, filter = %q", n, w.Find("budget/filter").Value)
	}
}

func TestKeyboardEdit(t *testing.T) {
	b, w := open(t, "")
	addExpense(t, w, "10", 0, "Lunch", "2026-11-01")
	addExpense(t, w, "20", 3, "Cinema", "2026-11-02")
	must(t, w.Press("mod-f"))
	must(t, w.Press("tab"))
	if got := w.Focused(); got != "budget/list" {
		t.Fatalf("Tab from search focused %q", got)
	}
	must(t, w.Press("down"))
	if n := w.Find("budget/list/2"); n == nil || !n.Selected || b.editing != 0 {
		t.Fatalf("Down should only select the newest expense: %+v", n)
	}
	must(t, w.Press("down"))
	if n := w.Find("budget/list/1"); n == nil || !n.Selected || b.editing != 0 {
		t.Fatalf("Down should select the next expense: %+v", n)
	}
	must(t, w.Press("enter"))
	if b.editing != 1 || w.Focused() != "budget/edit/body/fields/amount" {
		t.Fatalf("Enter edited %d, focus = %q", b.editing, w.Focused())
	}
	must(t, w.Press("escape"))
	w.Settle()
	if got := w.Focused(); got != "budget/list" {
		t.Fatalf("focus after Escape = %q", got)
	}
	must(t, w.Dispatch(SetFilter.With("Food")))
	if n := w.Find("budget/list/1"); n == nil || !n.Selected {
		t.Fatalf("selection did not follow the expense after filtering: %+v", n)
	}
	if errs := w.Errors(); len(errs) != 0 {
		t.Fatal(errs)
	}
}

func TestEditAndDelete(t *testing.T) {
	path := filepath.Join(t.TempDir(), "budget", "expenses.json")
	b, w := open(t, path)
	addExpense(t, w, "10", 0, "Lunch", "2026-11-01")
	addExpense(t, w, "20", 3, "Cinema", "2026-11-02")

	// Click a row to edit it in the dialog.
	must(t, w.Click("budget/list/1/row"))
	if w.Focused() != "budget/edit/body/fields/amount" {
		t.Fatalf("focus = %q", w.Focused())
	}
	must(t, w.Press("mod-a"))
	w.Type("0")
	must(t, w.Press("enter"))
	if got := label(w, "budget/edit/body/fields/error"); !strings.Contains(got, "greater than 0") {
		t.Fatalf("edit error = %q", got)
	}
	must(t, w.Press("mod-a"))
	w.Type("12.50")
	must(t, w.Click("budget/edit/body/fields/note"))
	must(t, w.Press("mod-a"))
	w.Type("Team lunch")
	must(t, w.Click("budget/edit/body/fields/submit"))
	if w.Find("budget/edit") != nil {
		t.Fatal("dialog should close after save")
	}
	if got := strings.Join(rows(w), "|"); got != "2026-11-02 Fun $20.00 Cinema|2026-11-01 Food $12.50 Team lunch" {
		t.Fatalf("rows = %q", got)
	}
	// Cancel and Escape (even from a focused field) discard changes.
	must(t, w.Click("budget/list/2/row"))
	w.Type("9")
	must(t, w.Click("budget/edit/cancel"))
	if w.Find("budget/edit") != nil || label(w, "budget/summary/total") != "$32.50" {
		t.Fatal("cancel should discard the edit")
	}
	must(t, w.Click("budget/list/2/row"))
	w.Type("9")
	must(t, w.Press("escape"))
	if w.Find("budget/edit") != nil || label(w, "budget/summary/total") != "$32.50" {
		t.Fatal("escape should discard the edit")
	}
	// Delete from the row (does not open the editor).
	must(t, w.Click("budget/list/2/row/delete"))
	if w.Find("budget/edit") != nil {
		t.Fatal("delete opened the editor")
	}
	if got := strings.Join(rows(w), "|"); got != "2026-11-01 Food $12.50 Team lunch" {
		t.Fatalf("rows after delete = %q", got)
	}

	// Persistence round-trip.
	again, err := NewBudget(path)
	must(t, err)
	if len(again.store.Items) != 1 || again.store.Items[0] != b.store.Items[0] {
		t.Fatalf("reloaded = %+v", again.store.Items)
	}
	must(t, again.store.Add(Expense{Cents: 1, Category: "Other", Date: "2026-11-03"}))
	if again.store.Items[1].ID != 2 {
		t.Fatalf("next ID after reload = %d", again.store.Items[1].ID)
	}
	if errs := w.Errors(); len(errs) != 0 {
		t.Fatal(errs)
	}
}

func TestFilterCapability(t *testing.T) {
	b, w := open(t, "")
	c := w.Agent()
	filter := agent.InvokeParams{Action: "budget.filter", Arg: json.RawMessage(`"Food"`)}
	_, err := c.Hello(agent.HelloParams{Client: "test"})
	must(t, err)
	if _, err = c.Invoke(filter); agent.ErrorCode(err) != agent.ErrDenied || b.filter != "" {
		t.Fatalf("read-only filter: %q, %v", b.filter, err)
	}
	_, err = c.Hello(agent.HelloParams{Client: "test", Capabilities: []string{agent.CapInteract}})
	must(t, err)
	_, err = c.Invoke(filter)
	must(t, err)
	if got := w.Find("budget/filter").Value; got != "Food" {
		t.Fatalf("interactive filter = %q", got)
	}
}

func TestAgent(t *testing.T) {
	_, w := open(t, "")
	c := w.Agent()
	_, err := c.Hello(agent.HelloParams{Client: "test", Capabilities: []string{agent.CapMutate}})
	must(t, err)

	obs, err := c.Observe(agent.ObserveParams{})
	must(t, err)
	res, err := c.Act(agent.ActParams{Rev: obs.Rev, Target: "budget/form/amount", Op: agent.OpSetValue, Value: json.RawMessage(`"7.5"`)})
	must(t, err)
	_, err = c.Act(agent.ActParams{Rev: res.Rev, Target: "budget/form/note", Op: agent.OpSetValue, Value: json.RawMessage(`"Agent snack"`)})
	must(t, err)
	_, err = c.Invoke(agent.InvokeParams{Action: "budget.add", RequestID: "add-1"})
	must(t, err)
	if got := strings.Join(rows(w), "|"); got != "2026-11-10 Food $7.50 Agent snack" {
		t.Fatalf("rows = %q", got)
	}
	// Invalid input fails the action.
	_, err = c.Invoke(agent.InvokeParams{Action: "budget.add"})
	if agent.ErrorCode(err) != agent.ErrFailed {
		t.Fatalf("expected failed, got %v", err)
	}
	// Typed arguments: filter, edit, delete.
	_, err = c.Invoke(agent.InvokeParams{Action: "budget.filter", Arg: json.RawMessage(`"Transport"`)})
	must(t, err)
	if w.Find("budget/empty") == nil {
		t.Fatal("filter via agent failed")
	}
	_, err = c.Invoke(agent.InvokeParams{Action: "budget.filter", Arg: json.RawMessage(`"All"`)})
	must(t, err)
	_, err = c.Invoke(agent.InvokeParams{Action: "budget.edit", Arg: json.RawMessage(`1`)})
	must(t, err)
	if w.Find("budget/edit/body/fields/amount").Value != "7.50" {
		t.Fatal("edit dialog not open")
	}
	_, err = c.Invoke(agent.InvokeParams{Action: "budget.cancel_edit"})
	must(t, err)
	w.Settle() // Closing the dialog also presents the restored focus.
	obs, err = c.Observe(agent.ObserveParams{})
	must(t, err)
	_, err = c.Act(agent.ActParams{Rev: obs.Rev, Target: "budget/list/1/row/delete", Op: agent.OpActivate})
	must(t, err)
	if len(rows(w)) != 0 {
		t.Fatal("delete via agent failed")
	}
}

package main

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/linuxsong/ambi/internal/testexcl"
	"github.com/linuxsong/ambi/ui"
)

func labels(items []ui.Completion) []string {
	out := []string{}
	for _, it := range items {
		out = append(out, it.Label)
	}
	return out
}

func item(t *testing.T, items []ui.Completion, label string) ui.Completion {
	t.Helper()
	for _, it := range items {
		if it.Label == label {
			return it
		}
	}
	t.Fatalf("no item %q in %q", label, labels(items))
	return ui.Completion{}
}

func fieldNames() []string {
	var out []string
	for _, f := range sampleFields {
		out = append(out, f.Name)
	}
	return out
}

func TestCompleteSearch(t *testing.T) {
	s := &source{fields: sampleFields, history: sampleHistory}
	h, fields := sampleHistory, fieldNames()
	logic := []string{"AND", "OR", "NOT", "AND NOT", "| SELECT"}
	for _, c := range []struct {
		name, text string
		caret      int // -1: at the end
		want       []string
	}{
		{"empty: history, then fields", "", -1, append(slices.Clone(h[:5]), fields...)},
		{"word: history with prefix matches first, then fields", "lev", -1, []string{h[0], h[1], h[3], "level"}},
		{"history matches the whole text", "error AND", -1, []string{h[0], h[1], "AND", "AND NOT"}},
		{"after a condition: logic operators, fields", `level:"error" `, -1, append(slices.Clone(logic), fields...)},
		{"after a logic operator: fields only", "level:error AND ", -1, fields},
		{"after a logic operator, filtered", "service:payment and le", -1, []string{"level", "__FILENAME__"}},
		{"exact text field: its operator", "level", -1, []string{":"}},
		{"exact numeric field: its operators", "status", -1, []string{":", "=", ">", "<", ">=", "<="}},
		{"value of an unknown field: matching history only", "nope:x", -1, []string{}},
		{"a quoted | is not the pipe", `msg:"a|b" lev`, -1, []string{"level"}},
		{"caret before the pipe: search", "lev | SELECT 1", 3, []string{"level"}},
		{"fields fuzzy matched, best first", "x AND ms", -1, []string{"msg", "latency_ms"}},
		{"three letters with gaps", "x AND met", -1, []string{"method", "__TIMESTAMP__"}},
	} {
		caret := c.caret
		if caret < 0 {
			caret = len(c.text)
		}
		items, lookup := s.complete(c.text, caret)
		if lookup != nil || !slices.Equal(labels(items), c.want) {
			t.Errorf("%s: complete(%q, %d) = %q, lookup %+v; want %q", c.name, c.text, caret, labels(items), lookup, c.want)
		}
	}

	// Ranges, inserted text and retriggering.
	items, _ := s.complete("lev", 3)
	if it := item(t, items, h[0]); it.From != 0 || it.To != 3 || it.Insert != "" || it.Retrigger ||
		!slices.Equal(it.Matched, []ui.TextRange{{Start: 0, End: 3}}) {
		t.Errorf("history item %+v: want [0, 3) matched at the start, no retrigger", it)
	}
	if it := item(t, items, "level"); it.From != 0 || it.To != 3 || it.Insert != "level:" || !it.Retrigger ||
		!slices.Equal(it.Matched, []ui.TextRange{{Start: 0, End: 3}}) {
		t.Errorf("text field %+v: want level:, retrigger and lev matched", it)
	}
	items, _ = s.complete("ORDERS", 6) // the history matches in the middle, ignoring case
	if it := item(t, items, h[0]); !slices.Equal(it.Matched, []ui.TextRange{{Start: 26, End: 32}}) {
		t.Errorf("history item %+v: want /orders matched", it)
	}
	items, _ = s.complete("x AND sta", 9)
	if it := item(t, items, "status"); it.From != 6 || it.To != 9 || it.Insert != "" || !it.Retrigger {
		t.Errorf("numeric field %+v: want status alone and retrigger (operators next)", it)
	}
	items, _ = s.complete("lev:x", 3)
	if it := item(t, items, "level"); it.Insert != "" || it.Retrigger {
		t.Errorf("field before an operator %+v: want no colon, no retrigger", it)
	}
	items, _ = s.complete("status", 6)
	if it := item(t, items, ">="); it.From != 6 || it.To != 6 || !it.Retrigger {
		t.Errorf("operator %+v", it)
	}
	items, _ = s.complete(`level:"error" a`, 15)
	if it := item(t, items, "AND"); it.From != 14 || it.To != 15 || it.Insert != "AND " || !it.Retrigger {
		t.Errorf("AND %+v: want AND plus a space and retrigger", it)
	}
}

func TestCompleteValues(t *testing.T) {
	s := &source{fields: sampleFields, history: sampleHistory}
	for _, c := range []struct {
		text, field, prefix string
		from                int
	}{
		{"level:", "level", "", 6},
		{"level:er", "level", "er", 6},
		{"x AND status >= 5", "status", "5", 16},
		{`msg:"订单`, "msg", "订单", 4},
		{`msg:"a:b`, "msg", "a:b", 4},
		{"path:/v1/o", "path", "/v1/o", 5},
		{`level:error AND msg:"a b`, "msg", "a b", 20},
	} {
		items, l := s.complete(c.text, len(c.text))
		if l == nil || items != nil || l.field.Name != c.field || l.prefix != c.prefix || l.from != c.from || l.to != len(c.text) {
			t.Errorf("complete(%q): lookup %+v, items %q; want %s %q from %d", c.text, l, labels(items), c.field, c.prefix, c.from)
		}
	}
	for _, text := range []string{`level:"error"`, "level:error ", "level:(a", "x | SELECT a = "} {
		if _, l := s.complete(text, len(text)); l != nil {
			t.Errorf("complete(%q): unexpected value lookup %+v", text, l)
		}
	}

	text := (&valueLookup{field: Field{"msg", "text"}, from: 4, to: 6}).items([]string{"error", `say "hi"`, "订单超时 ⏱"})
	if got := labels(text); !slices.Equal(got, []string{`"error"`, `"say \"hi\""`, `"订单超时 ⏱"`}) {
		t.Errorf("text values %q", got)
	}
	if it := text[0]; it.From != 4 || it.To != 6 || it.Insert != `"error" ` || !it.Retrigger {
		t.Errorf("value item %+v: want quoted, a space after, retrigger", it)
	}
	num := (&valueLookup{field: Field{"status", "long"}}).items([]string{"500"})
	if num[0].Label != "500" || num[0].Insert != "500 " {
		t.Errorf("numeric value %+v: want unquoted", num[0])
	}
}

func TestCompleteSQL(t *testing.T) {
	s := &source{fields: sampleFields, history: sampleHistory}
	items, _ := s.complete("* | SELECT avg", 14)
	if got := labels(items); !slices.Equal(got, []string{"avg(KEY)", "HAVING"}) { // HAVING with gaps
		t.Fatalf("avg: %q", got)
	}
	if it := items[0]; it.From != 11 || it.To != 14 || it.Info == nil || it.Info() == nil || it.Detail != "aggregate" {
		t.Errorf("function item %+v: want [11, 14) with info", it)
	}
	items, _ = s.complete("* | SELECT av", 13) // the prefix before HAVING containing "av"
	if got := labels(items); !slices.Equal(got, []string{"avg(KEY)", "HAVING"}) {
		t.Errorf("av: %q", got)
	}
	text := "x | SELECT count(*) AS n GROUP BY st"
	items, _ = s.complete(text, len(text))
	if got := labels(items); !slices.Equal(got, []string{"status", "approx_distinct(KEY)",
		"histogram(time_column, interval)", "host", "DISTINCT", "__TIMESTAMP__"}) {
		t.Errorf("st: %q", got)
	}
	text = "x | SELECT a GROUP BY a ORDER BY a gb"
	items, _ = s.complete(text, len(text))
	if got := labels(items); !slices.Equal(got, []string{"GROUP BY"}) {
		t.Errorf("gb: %q", got)
	}
	// Right after the pipe: ten keywords, every function and field, no history.
	items, _ = s.complete("level:error | ", 14)
	got := labels(items)
	if len(got) != 10+len(sqlFunctions)+len(sampleFields) || got[0] != "SELECT" || slices.Contains(got, sampleHistory[0]) {
		t.Errorf("after |: %q", got)
	}
}

func TestFetchValues(t *testing.T) {
	testexcl.Exclusive(t)
	if got := filterValues("level", "E"); !slices.Equal(got, []string{"error"}) {
		t.Errorf("level E: %q", got)
	}
	if got := filterValues("service", "订"); !slices.Equal(got, []string{"订单服务"}) {
		t.Errorf("service 订: %q", got)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	start := time.Now()
	if got := fetchValues(ctx, "level", ""); got != nil || time.Since(start) > 100*time.Millisecond {
		t.Errorf("cancelled fetch returned %q after %v", got, time.Since(start))
	}
}

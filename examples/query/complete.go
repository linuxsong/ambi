package main

import (
	"context"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/linuxsong/ambi/ui"
)

// Field is an index field of the log topic.
type Field struct {
	Name string
	Type string // "text", "long" or "double"
}

func (f Field) numeric() bool { return f.Type == "long" || f.Type == "double" }

// sampleFields is the index of the simulated topic, built-in __X__ fields
// last.
var sampleFields = []Field{
	{"level", "text"}, {"service", "text"}, {"path", "text"}, {"method", "text"},
	{"status", "long"}, {"latency_ms", "double"}, {"host", "text"}, {"trace_id", "text"},
	{"msg", "text"}, {"__SOURCE__", "text"}, {"__FILENAME__", "text"}, {"__TIMESTAMP__", "long"},
}

// sampleHistory is the query history, most recent first.
var sampleHistory = []string{
	`level:error AND path:"/v1/orders" | SELECT status, count(*) AS cnt GROUP BY status ORDER BY cnt DESC LIMIT 10`,
	`level:error AND service:order-api`,
	`status>=500 | SELECT histogram(cast(__TIMESTAMP__ AS timestamp), interval 1 minute) AS t, count(*) AS n GROUP BY t ORDER BY t`,
	`service:payment AND NOT level:debug`,
	`latency_ms>1000 | SELECT path, avg(latency_ms) AS avg_ms GROUP BY path ORDER BY avg_ms DESC LIMIT 20`,
	`msg:"订单超时 ⏱" OR msg:timeout`,
}

// sampleValues are the values the simulated server knows, most frequent
// first.
var sampleValues = map[string][]string{
	"level":   {"info", "warn", "error", "debug"},
	"service": {"order-api", "payment", "gateway", "user-center", "订单服务"},
	"path":    {"/v1/orders", "/v1/orders/{id}", "/v1/pay", "/v1/users/me", "/healthz"},
	"method":  {"GET", "POST", "PUT", "DELETE"},
	"status":  {"200", "201", "204", "400", "404", "500", "502"},
	"host":    {"web-1", "web-2", "web-3"},
	"msg":     {"order created", "payment timeout", "订单超时 ⏱", "upstream reset"},
}

// fetchValues simulates the server: after a network delay it returns up to
// ten values of field starting with prefix (ignoring case). It gives up
// when ctx is cancelled.
func fetchValues(ctx context.Context, field, prefix string) []string {
	t := time.NewTimer(200 * time.Millisecond)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return nil
	case <-t.C:
	}
	return filterValues(field, prefix)
}

func filterValues(field, prefix string) []string {
	var out []string
	for _, v := range sampleValues[field] {
		if len(out) < 10 && foldPrefix(v, prefix) >= 0 {
			out = append(out, v)
		}
	}
	return out
}

var sqlKeywordItems = []string{
	"SELECT", "DISTINCT", "AS", "FROM", "WHERE", "GROUP BY", "HAVING", "ORDER BY", "LIMIT", "ASC",
	"DESC", "JOIN", "LEFT JOIN", "ON", "AND", "OR", "NOT", "IN", "NOT IN", "BETWEEN", "LIKE",
	"IS NULL", "IS NOT NULL", "CASE", "WHEN", "THEN", "ELSE", "END", "OVER", "INTERVAL",
}

// sqlFunction is a CLS SQL function and what its info panel shows.
type sqlFunction struct {
	Signature, Category, Title, Description, Example string
}

var sqlFunctions = []sqlFunction{
	{"count(*)", "aggregate", "Count rows", "Counts all rows.", "level:error | SELECT count(*)"},
	{"count(KEY)", "aggregate", "Count values", "Counts the rows where KEY is not NULL.", "SELECT count(trace_id)"},
	{"avg(KEY)", "aggregate", "Average", "Returns the arithmetic mean of KEY.", "SELECT avg(latency_ms)"},
	{"sum(KEY)", "aggregate", "Sum", "Returns the sum of KEY.", "SELECT sum(latency_ms)"},
	{"min(KEY)", "aggregate", "Minimum", "Returns the smallest value of KEY.", "SELECT min(latency_ms)"},
	{"max(KEY)", "aggregate", "Maximum", "Returns the largest value of KEY.", "SELECT max(latency_ms)"},
	{"approx_distinct(KEY)", "estimate", "Approximate distinct count",
		"Estimates the number of distinct values of KEY.", "SELECT approx_distinct(trace_id)"},
	{"approx_percentile(KEY, percentage)", "estimate", "Approximate percentile",
		"Estimates the value of KEY at the given percentile (0 to 1).", "SELECT approx_percentile(latency_ms, 0.99)"},
	{"histogram(time_column, interval)", "time", "Time histogram",
		"Counts rows in time buckets of the given interval.",
		"SELECT histogram(cast(__TIMESTAMP__ AS timestamp), interval 1 minute) AS t, count(*) GROUP BY t"},
	{"date_trunc(unit, x)", "time", "Truncate time",
		"Truncates the timestamp x to second, minute, hour, day, week, month or year.", "SELECT date_trunc('hour', __TIMESTAMP__)"},
	{"round(x, n)", "math", "Round", "Rounds x to n decimal places.", "SELECT round(avg(latency_ms), 2)"},
	{"lower(KEY)", "string", "Lower case", "Converts KEY to lower case.", "SELECT lower(method)"},
	{"concat(KEY1, ..., KEYN)", "string", "Concatenate", "Joins the strings in order.", "SELECT concat(method, ' ', path)"},
	{"if(condition, true_value, false_value)", "conditional", "If",
		"Returns true_value when condition holds, otherwise false_value.", "SELECT if(status >= 500, 'error', 'ok')"},
	{"coalesce(x, ...)", "conditional", "First non-NULL", "Returns the first argument that is not NULL.",
		"SELECT coalesce(host, 'unknown')"},
}

// info is the panel shown next to the list while f is selected.
func (f sqlFunction) info() ui.Element {
	return ui.Div().Column().Gap(6).Width(300).
		Child(ui.Text(f.Title).TextRole(ui.TextRoleBodyStrong)).
		Child(ui.Text(f.Signature).Mono()).
		Child(ui.Text(f.Description).Opacity(0.75)).
		Child(ui.Text("Example").TextRole(ui.TextRoleCaption).Opacity(0.75)).
		Child(ui.Text(f.Example).TextRole(ui.TextRoleCaption).Mono())
}

// source computes the completions of the query box, modelled on welog's
// cls-completion.ts. It is pure: field values come from the server, so for
// them complete returns a valueLookup for the caller to run in the
// background. Items come filtered and in display order (the editor does
// neither): the history by a plain substring match, the rest with
// ui.FilterCompletions.
type source struct {
	fields  []Field
	history []string // most recent first
}

// valueLookup asks the server for values of field starting with prefix;
// accepting one replaces [from, to).
type valueLookup struct {
	field    Field
	prefix   string
	from, to int
}

// complete returns the items for text with the caret at caret, or the
// value lookup that will produce them.
func (s *source) complete(text string, caret int) ([]ui.Completion, *valueLookup) {
	if p := pipe(text); p >= 0 && p < caret {
		return s.sql(text, p+1, caret), nil
	}
	return s.search(text, caret)
}

// logicOps follow a complete search condition.
var logicOps = []struct{ label, insert string }{
	{"AND", "AND "}, {"OR", "OR "}, {"NOT", "NOT "}, {"AND NOT", "AND NOT "}, {"| SELECT", "| SELECT "},
}

var afterLogicOp = regexp.MustCompile(`(?i)(?:^|[\s(])(?:AND|OR|NOT)\s+$`)

// search completes the search part: history, operators after an exact
// field name, logic operators and field names (fuzzy matched), or values
// after key:.
func (s *source) search(text string, caret int) ([]ui.Completion, *valueLookup) {
	if field, value, from, ok := valueContext(text[:caret]); ok {
		for _, f := range s.fields {
			if f.Name == field {
				return nil, &valueLookup{field: f, prefix: strings.TrimPrefix(value, `"`), from: from, to: caret}
			}
		}
		return s.historyItems(text), nil
	}
	from := caret
	for from > 0 && strings.IndexByte(" \t\n:=><()", text[from-1]) < 0 {
		from--
	}
	word, follow := text[from:caret], followingOperator(text[caret:])
	for _, f := range s.fields {
		if f.Name == word && follow == "" {
			return operatorItems(f, caret), nil
		}
	}
	head := text[:from]
	afterLogic := afterLogicOp.MatchString(head)
	var items []ui.Completion
	if !afterLogic {
		items = s.historyItems(text)
	}
	var words []ui.Completion
	if !afterLogic && strings.TrimLeft(head, " \t\n(") != "" { // not at the start of the query
		for _, op := range logicOps {
			words = append(words, ui.Completion{Label: op.label, Detail: "syntax", From: from, To: caret,
				Insert: op.insert, Retrigger: true})
		}
	}
	for _, f := range s.fields {
		c := ui.Completion{Label: f.Name, Detail: f.Type, From: from, To: caret}
		switch {
		case follow != "": // an operator is already there
		case f.numeric(): // offer its operators next
			c.Retrigger = true
		default: // add ":" and offer its values next
			c.Insert, c.Retrigger = f.Name+":", true
		}
		words = append(words, c)
	}
	return append(items, ui.FilterCompletions(word, words)...), nil
}

// historyItems returns up to five history entries matching the whole text,
// prefix matches first, with the match marked. Accepting one replaces the
// whole text.
func (s *source) historyItems(text string) []ui.Completion {
	q := strings.TrimSpace(text)
	var prefix, contains []ui.Completion
	for _, h := range s.history {
		if h == q {
			continue
		}
		it := ui.Completion{Label: h, Detail: "history", From: 0, To: len(text)}
		if n := foldPrefix(h, q); n >= 0 {
			if n > 0 {
				it.Matched = []ui.TextRange{{Start: 0, End: n}}
			}
			prefix = append(prefix, it)
		} else if i, j := indexFold(h, q); i >= 0 {
			it.Matched = []ui.TextRange{{Start: i, End: j}}
			contains = append(contains, it)
		}
	}
	prefix = append(prefix, contains...)
	return prefix[:min(len(prefix), 5)]
}

func operatorItems(f Field, caret int) []ui.Completion {
	ops := []string{":"}
	if f.numeric() {
		ops = []string{":", "=", ">", "<", ">=", "<="}
	}
	items := make([]ui.Completion, len(ops))
	for i, op := range ops {
		items[i] = ui.Completion{Label: op, Detail: "operator", From: caret, To: caret, Retrigger: true}
	}
	return items
}

// items turns the server's values into completions: quoted for text
// fields, followed by a space and the next suggestions.
func (l *valueLookup) items(values []string) []ui.Completion {
	items := make([]ui.Completion, len(values))
	for i, v := range values {
		if !l.field.numeric() {
			v = strconv.Quote(v)
		}
		items[i] = ui.Completion{Label: v, Detail: l.field.Name, From: l.from, To: l.to, Insert: v + " ", Retrigger: true}
	}
	return items
}

// sql completes the SQL part (starting at start): keywords (at most ten),
// functions with their info panel and field names, fuzzy matched.
func (s *source) sql(text string, start, caret int) []ui.Completion {
	from := caret
	for from > start && isIdent(text[from-1]) {
		from--
	}
	var items []ui.Completion
	for _, kw := range sqlKeywordItems {
		items = append(items, ui.Completion{Label: kw, Detail: "keyword", From: from, To: caret})
	}
	for _, f := range sqlFunctions {
		items = append(items, ui.Completion{Label: f.Signature, Detail: f.Category, From: from, To: caret, Info: f.info})
	}
	for _, f := range s.fields {
		items = append(items, ui.Completion{Label: f.Name, Detail: f.Type, From: from, To: caret})
	}
	var out []ui.Completion
	keywords := 0
	for _, it := range ui.FilterCompletions(text[from:caret], items) {
		if it.Detail == "keyword" {
			if keywords++; keywords > 10 {
				continue
			}
		}
		out = append(out, it)
	}
	return out
}

// valueContext reports whether before (the text before the caret) ends in
// the value of a condition such as level:err or status>=5. It returns the
// field, the value typed so far (with its opening quote) and its start.
func valueContext(before string) (field, value string, from int, ok bool) {
	op, end, quoted := "", -1, false
	for i := 0; i < len(before); i++ {
		switch c := before[i]; {
		case c == '\\' && quoted:
			i++
		case c == '"':
			quoted = !quoted
		case quoted:
		case c == '<' || c == '>':
			op = before[i : i+1]
			if i+1 < len(before) && before[i+1] == '=' {
				op, i = before[i:i+2], i+1
			}
			end = i + 1
		case c == ':' || c == '=':
			op, end = before[i:i+1], i+1
		}
	}
	if end < 0 {
		return "", "", 0, false
	}
	value = strings.TrimLeft(before[end:], " \t")
	from = len(before) - len(value)
	if strings.HasPrefix(value, `"`) {
		if !quoted { // the quote is closed: the condition is complete
			return "", "", 0, false
		}
	} else if strings.ContainsAny(value, " \t\n:=><|()") { // on to the next condition
		return "", "", 0, false
	}
	head := strings.TrimRight(before[:end-len(op)], " \t\n")
	start := len(head)
	for start > 0 && strings.IndexByte(" \t\n:=><|()", head[start-1]) < 0 {
		start--
	}
	if start == len(head) {
		return "", "", 0, false
	}
	return head[start:], value, from, true
}

// followingOperator returns the operator right after the caret ("" if none).
func followingOperator(after string) string {
	s := strings.TrimLeft(after, " \t")
	for _, op := range []string{">=", "<=", ":", "=", ">", "<"} {
		if strings.HasPrefix(s, op) {
			return op
		}
	}
	return ""
}

// foldPrefix returns the length in bytes of the start of s that equals
// prefix ignoring case, or -1 when s does not start with prefix.
func foldPrefix(s, prefix string) int {
	i := 0
	for _, p := range prefix {
		if i >= len(s) {
			return -1
		}
		r, n := utf8.DecodeRuneInString(s[i:])
		if r != p && !strings.EqualFold(string(r), string(p)) {
			return -1
		}
		i += n
	}
	return i
}

// indexFold returns the byte range of the first match of sub in s ignoring
// case, or -1, -1.
func indexFold(s, sub string) (start, end int) {
	for i := range s {
		if n := foldPrefix(s[i:], sub); n >= 0 {
			return i, i + n
		}
	}
	return -1, -1
}
